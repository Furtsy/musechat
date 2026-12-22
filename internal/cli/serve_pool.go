package cli

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/Furtsy/musechat/internal/accounts"
	"github.com/Furtsy/musechat/internal/hatch"
	"github.com/Furtsy/musechat/internal/openaiserver"
	"github.com/Furtsy/musechat/internal/state"
)

// accountCooldown is how long an account whose session Muse rejected is left
// out of the rotation before it is tried again.
const accountCooldown = 10 * time.Minute

// maxPoolSessions bounds the session-affinity table so a long-running server
// cannot grow its memory without limit. Old entries are evicted one at a time.
const maxPoolSessions = 512

// poolMember is one saved account in the rotation. Its connection opens on
// first use.
type poolMember struct {
	label string
	open  func() (openaiserver.Asker, func(), error)
	asker openaiserver.Asker
	close func()
	// downUntil is when an account with a rejected session may be tried again.
	downUntil time.Time
	// ask is a capacity-one semaphore for this account. The chat service behind
	// one account mutates shared state and is not safe for concurrent asks, but
	// different accounts have separate services, so each member has its own
	// slot and only requests on the same account wait for each other. Unlike a
	// mutex, waiting on the slot respects the request context and queue-wait.
	ask chan struct{}
}

// errPoolClosed is returned once Close has begun; no new opens or asks start.
var errPoolClosed = errors.New("the account pool is closed")

// errPoolBusy is returned when a request waits out the queue-wait for an
// account slot. The HTTP layer maps it to 429 queue_timeout.
var errPoolBusy = errors.New("all saved accounts are busy")

// poolAsker spreads requests over several accounts, round robin. A request
// whose account answers "session expired" before producing any output moves to
// the next account; every other failure is returned as is, because retrying a
// prompt elsewhere could send it twice. An open failure before any prompt was
// sent may move on to the next healthy account. A chat belongs to the account
// that created it, so a known session id always goes back to that account.
//
// p.mu guards only bookkeeping (selections, opens, cooldowns, session
// affinity). It is never held across a network Ask or while waiting for a
// member's ask slot, so different accounts serve requests concurrently.
type poolAsker struct {
	mu        sync.Mutex
	members   []*poolMember
	next      int
	sessions  map[string]int
	now       func() time.Time
	queueWait time.Duration
	// wake is closed and replaced whenever a member slot is released or the
	// pool closes, broadcasting to every waiter.
	wake   chan struct{}
	closed bool
}

func newPoolAskerWithQueue(members []*poolMember, queueWait time.Duration) *poolAsker {
	if queueWait <= 0 {
		queueWait = openaiserver.DefaultQueueWait
	}
	for _, m := range members {
		if m != nil && m.ask == nil {
			m.ask = make(chan struct{}, 1)
		}
	}
	return &poolAsker{
		members:   members,
		sessions:  map[string]int{},
		now:       time.Now,
		queueWait: queueWait,
		wake:      make(chan struct{}),
	}
}

// Capacity reports how many accounts the pool rotates over: at most that many
// requests can run at once, one per account.
func (p *poolAsker) Capacity() int {
	if p == nil {
		return 0
	}
	return len(p.members)
}

// candidatesLocked chooses the account order for one request. The caller holds
// p.mu. A known session always goes back to its account; a new chat starts at
// the next account and advances the rotation right away so concurrent new
// chats land on different accounts instead of queueing behind the same one.
func (p *poolAsker) candidatesLocked(session string) []int {
	if idx, ok := p.sessions[session]; ok && session != "" {
		return []int{idx}
	}
	n := len(p.members)
	if n == 0 {
		return nil
	}
	start := p.next % n
	p.next = (start + 1) % n
	order := make([]int, 0, n)
	for i := 0; i < n; i++ {
		order = append(order, (start+i)%n)
	}
	return order
}

// rememberSessionLocked records which account owns a chat, evicting one old
// entry when the table is full. The caller holds p.mu.
func (p *poolAsker) rememberSessionLocked(session string, idx int) {
	if session == "" {
		return
	}
	if _, exists := p.sessions[session]; !exists && len(p.sessions) >= maxPoolSessions {
		for key := range p.sessions {
			delete(p.sessions, key)
			break
		}
	}
	p.sessions[session] = idx
}

func tryAcquireMember(m *poolMember) bool {
	select {
	case m.ask <- struct{}{}:
		return true
	default:
		return false
	}
}

func (p *poolAsker) notifyLocked() {
	if p.wake != nil {
		close(p.wake)
	}
	p.wake = make(chan struct{})
}

func (p *poolAsker) releaseMember(m *poolMember) {
	<-m.ask
	p.mu.Lock()
	p.notifyLocked()
	p.mu.Unlock()
}

// prepare readies the chosen account for one request. The caller holds the
// member's ask slot and must not hold p.mu, so opening one account never blocks
// the others. skip means the account is cooling down and the request moves on;
// the error carries the account label but never upstream details beyond the
// cause.
func (p *poolAsker) prepare(m *poolMember, session string) (asker openaiserver.Asker, skip bool, err error) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, false, errPoolClosed
	}
	if session == "" && p.now().Before(m.downUntil) {
		p.mu.Unlock()
		return nil, true, nil
	}
	asker = m.asker
	p.mu.Unlock()
	if asker != nil {
		return asker, false, nil
	}
	// The member's ask slot already makes this account single-opener; p.mu
	// stays free while the connection opens, which may take a network round
	// trip.
	opened, closer, openErr := m.open()
	if openErr != nil {
		if hatch.IsAuth(openErr) {
			p.mu.Lock()
			m.downUntil = p.now().Add(accountCooldown)
			p.mu.Unlock()
		}
		return nil, false, fmt.Errorf("account %q: %w", m.label, openErr)
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		if closer != nil {
			closer()
		}
		return nil, false, errPoolClosed
	}
	m.asker, m.close = opened, closer
	p.mu.Unlock()
	return opened, false, nil
}

func (p *poolAsker) Ask(ctx context.Context, prompt, session string, onDelta func(string)) (string, string, error) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return "", "", errPoolClosed
	}
	order := p.candidatesLocked(session)
	if p.wake == nil {
		p.wake = make(chan struct{})
	}
	p.mu.Unlock()

	wait := p.queueWait
	if wait <= 0 {
		wait = openaiserver.DefaultQueueWait
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()

	pending := append([]int(nil), order...)
	var lastErr error
	for len(pending) > 0 {
		if err := ctx.Err(); err != nil {
			return "", "", err
		}
		p.mu.Lock()
		if p.closed {
			p.mu.Unlock()
			return "", "", errPoolClosed
		}
		wake := p.wake
		now := p.now()
		eligible := make([]int, 0, len(pending))
		for _, idx := range pending {
			if session == "" && now.Before(p.members[idx].downUntil) {
				continue
			}
			eligible = append(eligible, idx)
		}
		p.mu.Unlock()
		if len(eligible) == 0 {
			break
		}
		// Prefer an idle account in rotation order, so a new chat does not
		// queue behind a busy account while another one is free.
		acquired := -1
		for i, idx := range eligible {
			if tryAcquireMember(p.members[idx]) {
				acquired = i
				break
			}
		}
		if acquired < 0 {
			pending = eligible
			select {
			case <-ctx.Done():
				return "", "", ctx.Err()
			case <-timer.C:
				return "", "", errPoolBusy
			case <-wake:
			}
			continue
		}
		idx := eligible[acquired]
		pending = append(append([]int(nil), eligible[:acquired]...), eligible[acquired+1:]...)
		m := p.members[idx]
		asker, skip, err := p.prepare(m, session)
		if err != nil {
			p.releaseMember(m)
			if errors.Is(err, errPoolClosed) {
				return "", "", err
			}
			// An account failed to open before any prompt was sent; another
			// healthy account can still serve the request. Auth failures were
			// already marked cooling down in prepare.
			lastErr = err
			continue
		}
		if skip {
			p.releaseMember(m)
			continue
		}
		emitted := false
		reply, used, err := asker.Ask(ctx, prompt, session, func(s string) {
			if s != "" {
				emitted = true
			}
			onDelta(s)
		})
		if err != nil && hatch.IsAuth(err) && !emitted && session == "" {
			p.mu.Lock()
			m.downUntil = p.now().Add(accountCooldown)
			p.mu.Unlock()
			p.releaseMember(m)
			lastErr = fmt.Errorf("account %q: %w", m.label, err)
			continue
		}
		if err == nil {
			p.mu.Lock()
			p.rememberSessionLocked(used, idx)
			p.mu.Unlock()
		}
		p.releaseMember(m)
		return reply, used, err
	}
	if lastErr == nil {
		lastErr = errors.New("no saved account is available")
	}
	return "", "", lastErr
}

// Close stops new requests and opens, waits for any request currently asking
// each account, and closes the opened connections. It is safe to call more
// than once. Server shutdown cancels in-flight requests, so those asks finish
// or return their cancelled error before Close closes the connection.
func (p *poolAsker) Close() {
	p.mu.Lock()
	p.closed = true
	p.notifyLocked()
	members := p.members
	p.mu.Unlock()
	for _, m := range members {
		m.ask <- struct{}{}
		p.mu.Lock()
		closer := m.close
		m.asker, m.close = nil, nil
		p.mu.Unlock()
		if closer != nil {
			closer()
		}
		<-m.ask
	}
}

// openPersisted opens one account profile and writes its refreshed session
// back to that profile's own file after a successful open and on close. It
// never touches the active session or the accounts index.
func openPersisted(accountID string, st *state.State, open func(*state.State) (openaiserver.Asker, func(), error), log func(string, string)) (openaiserver.Asker, func(), error) {
	asker, closer, err := open(st)
	if err != nil {
		return nil, nil, err
	}
	persist := func() {
		if saveErr := accounts.SaveProfileState(accountID, *st); saveErr != nil && log != nil {
			log(fmt.Sprintf("Could not save refreshed session for account %q: %v", accountID, saveErr), "verbose")
		}
	}
	persist()
	return asker, func() {
		persist()
		if closer != nil {
			closer()
		}
	}, nil
}

// poolFromAccounts builds the rotation from every saved account.
func poolFromAccounts(f flags, log func(string, string), queueWait time.Duration) (*poolAsker, error) {
	profiles, err := accounts.Profiles()
	if err != nil {
		return nil, err
	}
	if len(profiles) < 2 {
		return nil, usagef("--rotate needs at least two saved accounts (found %d); add one with `musechat account add`", len(profiles))
	}
	members := make([]*poolMember, len(profiles))
	for i, profile := range profiles {
		st := profile.State
		accountID := profile.Info.ID
		members[i] = &poolMember{label: profile.Info.Label, open: func() (openaiserver.Asker, func(), error) {
			return openPersisted(accountID, &st, func(st *state.State) (openaiserver.Asker, func(), error) {
				client, service, err := connect(st, f, log)
				if err != nil {
					return nil, nil, err
				}
				return &serviceAsker{service: service, st: st}, client.Close, nil
			}, log)
		}}
	}
	return newPoolAskerWithQueue(members, queueWait), nil
}
