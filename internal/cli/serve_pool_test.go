package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Furtsy/musechat/internal/accounts"
	"github.com/Furtsy/musechat/internal/hatch"
	"github.com/Furtsy/musechat/internal/openaiserver"
	"github.com/Furtsy/musechat/internal/state"
)

type scriptedAsker struct {
	name  string
	calls int
	err   error
}

func (a *scriptedAsker) Ask(_ context.Context, _, session string, onDelta func(string)) (string, string, error) {
	a.calls++
	if a.err != nil {
		return "", "", a.err
	}
	onDelta("x")
	return a.name + " reply", a.name + "-chat", nil
}

func member(name string, a *scriptedAsker) *poolMember {
	return &poolMember{label: name, open: func() (openaiserver.Asker, func(), error) { return a, func() {}, nil }}
}

var errExpired = &hatch.HTTPError{Status: 401, Method: "GET", Path: "/x"}

func TestPoolRotatesRoundRobin(t *testing.T) {
	a, b := &scriptedAsker{name: "a"}, &scriptedAsker{name: "b"}
	p := newPoolAsker([]*poolMember{member("a", a), member("b", b)})
	var got []string
	for i := 0; i < 4; i++ {
		reply, _, err := p.Ask(context.Background(), "hi", "", func(string) {})
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, reply)
	}
	if strings.Join(got, ",") != "a reply,b reply,a reply,b reply" {
		t.Fatalf("order = %v", got)
	}
}

func TestPoolSkipsExpiredAccountAndRecovers(t *testing.T) {
	a, b := &scriptedAsker{name: "a", err: errExpired}, &scriptedAsker{name: "b"}
	now := time.Now()
	p := newPoolAsker([]*poolMember{member("a", a), member("b", b)})
	p.now = func() time.Time { return now }
	for i := 0; i < 3; i++ {
		reply, _, err := p.Ask(context.Background(), "hi", "", func(string) {})
		if err != nil || reply != "b reply" {
			t.Fatalf("ask %d: %q %v", i, reply, err)
		}
	}
	if a.calls != 1 {
		t.Fatalf("expired account was asked %d times, want 1 (cooldown)", a.calls)
	}
	a.err = nil
	now = now.Add(accountCooldown + time.Second)
	// After the cooldown the account is tried again; round robin reaches it.
	seen := map[string]bool{}
	for i := 0; i < 2; i++ {
		reply, _, _ := p.Ask(context.Background(), "hi", "", func(string) {})
		seen[reply] = true
	}
	if !seen["a reply"] {
		t.Fatalf("account never came back after cooldown: %v", seen)
	}
}

func TestPoolDoesNotRetryOtherErrors(t *testing.T) {
	boom := errors.New("upstream exploded")
	a, b := &scriptedAsker{name: "a", err: boom}, &scriptedAsker{name: "b"}
	p := newPoolAsker([]*poolMember{member("a", a), member("b", b)})
	if _, _, err := p.Ask(context.Background(), "hi", "", func(string) {}); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if b.calls != 0 {
		t.Fatal("a non-auth failure must not resend the prompt to another account")
	}
}

func TestPoolRoutesKnownSessionBackToItsAccount(t *testing.T) {
	a, b := &scriptedAsker{name: "a"}, &scriptedAsker{name: "b"}
	p := newPoolAsker([]*poolMember{member("a", a), member("b", b)})
	_, used, _ := p.Ask(context.Background(), "hi", "", func(string) {}) // a
	_, _, _ = p.Ask(context.Background(), "hi", "", func(string) {})     // b
	if _, _, err := p.Ask(context.Background(), "again", used, func(string) {}); err != nil {
		t.Fatal(err)
	}
	if a.calls != 2 || b.calls != 1 {
		t.Fatalf("calls a=%d b=%d, want a=2 b=1", a.calls, b.calls)
	}
}

func TestPoolAllAccountsExpired(t *testing.T) {
	a, b := &scriptedAsker{name: "a", err: errExpired}, &scriptedAsker{name: "b", err: errExpired}
	p := newPoolAsker([]*poolMember{member("a", a), member("b", b)})
	_, _, err := p.Ask(context.Background(), "hi", "", func(string) {})
	if err == nil || !hatch.IsAuth(err) {
		t.Fatalf("err = %v, want an auth error", err)
	}
}

// blockingAsker keeps one Ask in flight until release is closed and records
// how many asks overlapped, so tests can prove serialization or concurrency.
type blockingAsker struct {
	name    string
	mu      sync.Mutex
	active  int
	maxSeen int
	entered chan string
	release chan struct{}
}

func (a *blockingAsker) Ask(ctx context.Context, _, _ string, onDelta func(string)) (string, string, error) {
	a.mu.Lock()
	a.active++
	if a.active > a.maxSeen {
		a.maxSeen = a.active
	}
	a.mu.Unlock()
	a.entered <- a.name
	select {
	case <-a.release:
	case <-ctx.Done():
		a.mu.Lock()
		a.active--
		a.mu.Unlock()
		return "", "", ctx.Err()
	}
	onDelta(a.name + " delta")
	a.mu.Lock()
	a.active--
	a.mu.Unlock()
	return a.name + " reply", a.name + "-chat", nil
}

func blockingMember(name string, a *blockingAsker, closer func()) *poolMember {
	return &poolMember{label: name, open: func() (openaiserver.Asker, func(), error) {
		return a, closer, nil
	}}
}

func TestPoolCapacityMatchesMembers(t *testing.T) {
	p := newPoolAsker([]*poolMember{member("a", &scriptedAsker{name: "a"}), member("b", &scriptedAsker{name: "b"})})
	if p.Capacity() != 2 {
		t.Fatalf("Capacity = %d, want 2", p.Capacity())
	}
	var nilPool *poolAsker
	if nilPool.Capacity() != 0 {
		t.Fatal("nil pool capacity must be 0")
	}
}

func TestPoolRunsDifferentAccountsConcurrently(t *testing.T) {
	release := make(chan struct{})
	a := &blockingAsker{name: "a", entered: make(chan string, 2), release: release}
	b := &blockingAsker{name: "b", entered: make(chan string, 2), release: release}
	p := newPoolAsker([]*poolMember{blockingMember("a", a, nil), blockingMember("b", b, nil)})

	type result struct {
		reply string
		err   error
	}
	done := make(chan result, 2)
	for i := 0; i < 2; i++ {
		go func() {
			reply, _, err := p.Ask(context.Background(), "hi", "", func(string) {})
			done <- result{reply, err}
		}()
	}
	seen := map[string]bool{}
	for i := 0; i < 2; i++ {
		select {
		case name := <-a.entered:
			seen[name] = true
		case name := <-b.entered:
			seen[name] = true
		case <-time.After(2 * time.Second):
			t.Fatal("two requests on different accounts did not overlap")
		}
	}
	if !seen["a"] || !seen["b"] {
		t.Fatalf("both accounts should have started, got %v", seen)
	}
	close(release)
	replies := map[string]bool{}
	for i := 0; i < 2; i++ {
		select {
		case res := <-done:
			if res.err != nil {
				t.Fatal(res.err)
			}
			replies[res.reply] = true
		case <-time.After(2 * time.Second):
			t.Fatal("concurrent requests did not finish")
		}
	}
	if !replies["a reply"] || !replies["b reply"] {
		t.Fatalf("replies = %v", replies)
	}
}

func TestPoolSerializesSameAccountRequests(t *testing.T) {
	release := make(chan struct{})
	a := &blockingAsker{name: "a", entered: make(chan string, 2), release: release}
	b := &blockingAsker{name: "b", entered: make(chan string, 2), release: release}
	p := newPoolAsker([]*poolMember{blockingMember("a", a, nil), blockingMember("b", b, nil)})
	// Pin a known session to account "a": both requests must go to that account.
	p.sessions["a-chat"] = 0

	done := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() {
			_, _, err := p.Ask(context.Background(), "hi", "a-chat", func(string) {})
			done <- err
		}()
	}
	select {
	case <-a.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("first request never reached account a")
	}
	select {
	case <-a.entered:
		t.Fatal("second request on the same account overlapped the first")
	case <-time.After(50 * time.Millisecond):
	}
	if len(b.entered) != 0 {
		t.Fatal("known session was routed to another account")
	}
	close(release)
	for i := 0; i < 2; i++ {
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("serialized requests did not finish")
		}
	}
	a.mu.Lock()
	maxSeen := a.maxSeen
	a.mu.Unlock()
	if maxSeen != 1 {
		t.Fatalf("max concurrent asks on one account = %d, want 1", maxSeen)
	}
}

func TestPoolCloseWaitsForInFlightAskAndRejectsNew(t *testing.T) {
	release := make(chan struct{})
	a := &blockingAsker{name: "a", entered: make(chan string, 2), release: release}
	closed := 0
	p := newPoolAsker([]*poolMember{blockingMember("a", a, func() { closed++ })})

	askDone := make(chan error, 1)
	go func() {
		_, _, err := p.Ask(context.Background(), "hi", "", func(string) {})
		askDone <- err
	}()
	select {
	case <-a.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("ask never reached the account")
	}

	closeDone := make(chan struct{})
	go func() {
		p.Close()
		close(closeDone)
	}()
	select {
	case <-closeDone:
		t.Fatal("Close returned while an ask was in flight")
	case <-time.After(50 * time.Millisecond):
	}
	if _, _, err := p.Ask(context.Background(), "hi", "", func(string) {}); !errors.Is(err, errPoolClosed) {
		t.Fatalf("ask during Close: err = %v, want errPoolClosed", err)
	}

	close(release)
	select {
	case err := <-askDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("in-flight ask did not finish")
	}
	select {
	case <-closeDone:
	case <-time.After(2 * time.Second):
		t.Fatal("Close did not finish after the ask")
	}
	if closed != 1 {
		t.Fatalf("closed = %d, want 1", closed)
	}
	if _, _, err := p.Ask(context.Background(), "hi", "", func(string) {}); !errors.Is(err, errPoolClosed) {
		t.Fatalf("ask after Close: err = %v, want errPoolClosed", err)
	}
	// Close is idempotent.
	p.Close()
	if closed != 1 {
		t.Fatalf("second Close closed %d times, want 1", closed)
	}
}

func TestPoolCloseDuringOpenDiscardsConnection(t *testing.T) {
	releaseOpen := make(chan struct{})
	opened := make(chan struct{})
	closed := 0
	p := newPoolAsker([]*poolMember{{label: "a", open: func() (openaiserver.Asker, func(), error) {
		close(opened)
		<-releaseOpen
		return &scriptedAsker{name: "a"}, func() { closed++ }, nil
	}}})

	askDone := make(chan error, 1)
	go func() {
		_, _, err := p.Ask(context.Background(), "hi", "", func(string) {})
		askDone <- err
	}()
	<-opened
	closeDone := make(chan struct{})
	go func() {
		p.Close()
		close(closeDone)
	}()
	// Close blocks behind the member lock while the open is in flight.
	select {
	case <-closeDone:
		t.Fatal("Close returned while a connection was opening")
	case <-time.After(50 * time.Millisecond):
	}
	close(releaseOpen)
	select {
	case err := <-askDone:
		if !errors.Is(err, errPoolClosed) {
			t.Fatalf("ask opened after Close: err = %v, want errPoolClosed", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ask did not finish")
	}
	select {
	case <-closeDone:
	case <-time.After(2 * time.Second):
		t.Fatal("Close did not finish")
	}
	if closed != 1 {
		t.Fatalf("discarded connection closers = %d, want 1", closed)
	}
}

func TestPoolNewChatPrefersIdleAccount(t *testing.T) {
	release := make(chan struct{})
	a := &blockingAsker{name: "a", entered: make(chan string, 2), release: release}
	b := &blockingAsker{name: "b", entered: make(chan string, 2), release: release}
	p := newPoolAsker([]*poolMember{blockingMember("a", a, nil), blockingMember("b", b, nil)})
	// Keep account "a" busy with a known chat while p.next still points at it.
	p.sessions["a-chat"] = 0

	done := make(chan error, 2)
	go func() {
		_, _, err := p.Ask(context.Background(), "hi", "a-chat", func(string) {})
		done <- err
	}()
	select {
	case <-a.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("pinned chat never reached account a")
	}
	go func() {
		_, _, err := p.Ask(context.Background(), "hi", "", func(string) {})
		done <- err
	}()
	select {
	case name := <-b.entered:
		if name != "b" {
			t.Fatalf("entered %q, want b", name)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("new chat queued behind busy account a instead of using idle b")
	}
	close(release)
	for i := 0; i < 2; i++ {
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("requests did not finish")
		}
	}
}

func TestPoolQueueWaitExpiresBusy(t *testing.T) {
	release := make(chan struct{})
	a := &blockingAsker{name: "a", entered: make(chan string, 2), release: release}
	p := newPoolAskerWithQueue([]*poolMember{blockingMember("a", a, nil)}, 40*time.Millisecond)
	p.sessions["a-chat"] = 0

	firstDone := make(chan error, 1)
	go func() {
		_, _, err := p.Ask(context.Background(), "hi", "a-chat", func(string) {})
		firstDone <- err
	}()
	select {
	case <-a.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("first request never reached account a")
	}

	result := make(chan error, 1)
	go func() {
		_, _, err := p.Ask(context.Background(), "hi", "a-chat", func(string) {})
		result <- err
	}()
	select {
	case err := <-result:
		if !errors.Is(err, errPoolBusy) {
			t.Fatalf("queued ask err = %v, want errPoolBusy", err)
		}
		if status, code := serveStatus(err); status != 429 || code != "queue_timeout" {
			t.Fatalf("serveStatus(errPoolBusy) = %d %q, want 429 queue_timeout", status, code)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("queued request hung past queue-wait")
	}
	close(release)
	select {
	case err := <-firstDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("first request did not finish")
	}
}

func TestPoolQueueWaitHonoursContextCancellation(t *testing.T) {
	release := make(chan struct{})
	a := &blockingAsker{name: "a", entered: make(chan string, 2), release: release}
	p := newPoolAsker([]*poolMember{blockingMember("a", a, nil)})
	p.sessions["a-chat"] = 0

	firstDone := make(chan error, 1)
	go func() {
		_, _, err := p.Ask(context.Background(), "hi", "a-chat", func(string) {})
		firstDone <- err
	}()
	select {
	case <-a.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("first request never reached account a")
	}

	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() {
		_, _, err := p.Ask(ctx, "hi", "a-chat", func(string) {})
		result <- err
	}()
	select {
	case err := <-result:
		t.Fatalf("queued request finished before cancel: %v", err)
	case <-time.After(30 * time.Millisecond):
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("queued ask err = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancelled queued request did not return")
	}
	close(release)
	select {
	case err := <-firstDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("first request did not finish")
	}
}

func TestPoolOpenFailureFailsOverToHealthyAccount(t *testing.T) {
	boom := errors.New("temporary network failure")
	b := &scriptedAsker{name: "b"}
	p := newPoolAsker([]*poolMember{
		{label: "a", open: func() (openaiserver.Asker, func(), error) { return nil, nil, boom }},
		member("b", b),
	})
	reply, _, err := p.Ask(context.Background(), "hi", "", func(string) {})
	if err != nil {
		t.Fatalf("ask failed instead of failing over: %v", err)
	}
	if reply != "b reply" || b.calls != 1 {
		t.Fatalf("reply = %q, calls b = %d, want b reply/1", reply, b.calls)
	}

	// When every account fails to open, the last open error is returned.
	last := errors.New("also down")
	p2 := newPoolAsker([]*poolMember{
		{label: "a", open: func() (openaiserver.Asker, func(), error) { return nil, nil, boom }},
		{label: "b", open: func() (openaiserver.Asker, func(), error) { return nil, nil, last }},
	})
	if _, _, err := p2.Ask(context.Background(), "hi", "", func(string) {}); !errors.Is(err, last) {
		t.Fatalf("all-open-fail err = %v, want %v", err, last)
	}
}

func TestPoolAuthOpenFailureMarksCooldown(t *testing.T) {
	opens := 0
	b := &scriptedAsker{name: "b"}
	p := newPoolAsker([]*poolMember{
		{label: "a", open: func() (openaiserver.Asker, func(), error) {
			opens++
			return nil, nil, errExpired
		}},
		member("b", b),
	})
	now := time.Now()
	p.now = func() time.Time { return now }
	for i := 0; i < 3; i++ {
		if _, _, err := p.Ask(context.Background(), "hi", "", func(string) {}); err != nil {
			t.Fatalf("ask %d: %v", i, err)
		}
	}
	if opens != 1 {
		t.Fatalf("auth-failed opener called %d times, want 1 (cooldown)", opens)
	}
}

type deltaThenErrorAsker struct {
	err error
}

func (a *deltaThenErrorAsker) Ask(_ context.Context, _, _ string, onDelta func(string)) (string, string, error) {
	onDelta("partial")
	return "", "", a.err
}

func TestPoolDoesNotFailoverAfterDeltaEmitted(t *testing.T) {
	a := &deltaThenErrorAsker{err: errExpired}
	b := &scriptedAsker{name: "b"}
	aMember := &poolMember{label: "a", open: func() (openaiserver.Asker, func(), error) { return a, func() {}, nil }}
	p := newPoolAsker([]*poolMember{aMember, member("b", b)})
	var got strings.Builder
	_, _, err := p.Ask(context.Background(), "hi", "", func(s string) { got.WriteString(s) })
	if err == nil || !hatch.IsAuth(err) {
		t.Fatalf("err = %v, want auth error", err)
	}
	if b.calls != 0 {
		t.Fatal("prompt was retried on another account after output was emitted")
	}
	if got.String() != "partial" {
		t.Fatalf("deltas = %q, want partial", got.String())
	}
}

type countingAsker struct {
	n int
}

func (a *countingAsker) Ask(_ context.Context, _, _ string, _ func(string)) (string, string, error) {
	a.n++
	return "reply", fmt.Sprintf("chat-%d", a.n), nil
}

func TestPoolSessionAffinityTableIsBounded(t *testing.T) {
	p := newPoolAsker([]*poolMember{member("a", nil)})
	// Replace the scripted member with an asker returning a unique session id.
	p.members[0].open = func() (openaiserver.Asker, func(), error) {
		return &countingAsker{}, func() {}, nil
	}
	for i := 0; i < maxPoolSessions+25; i++ {
		if _, _, err := p.Ask(context.Background(), "hi", "", func(string) {}); err != nil {
			t.Fatalf("ask %d: %v", i, err)
		}
	}
	p.mu.Lock()
	size := len(p.sessions)
	p.mu.Unlock()
	if size > maxPoolSessions || size == 0 {
		t.Fatalf("session affinity table size = %d, want 1..%d", size, maxPoolSessions)
	}
}

func TestOpenPersistedSavesProfileStateWithoutClobberingActive(t *testing.T) {
	saveServeAccountsForTest(t, "Work", "Personal")
	before, err := accounts.List()
	if err != nil {
		t.Fatal(err)
	}
	profiles, err := accounts.Profiles()
	if err != nil || len(profiles) != 2 {
		t.Fatalf("profiles = %d, err = %v", len(profiles), err)
	}
	profile := profiles[0]
	activeBefore, err := state.Load()
	if err != nil {
		t.Fatal(err)
	}
	closed := 0
	st := profile.State
	_, closer, err := openPersisted(profile.Info.ID, &st, func(st *state.State) (openaiserver.Asker, func(), error) {
		st.VMID = "vm-refreshed"
		st.AuthToken = "auth-refreshed"
		st.NotaryToken = "notary-refreshed"
		st.Cookies["hatch_sess"] = "refreshed-cookie"
		return &scriptedAsker{name: "p"}, func() { closed++ }, nil
	}, func(string, string) {})
	if err != nil {
		t.Fatal(err)
	}
	st.NotaryToken = "notary-on-close"
	closer()
	if closed != 1 {
		t.Fatalf("closed = %d, want 1", closed)
	}

	reloaded, err := accounts.Profiles()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, item := range reloaded {
		if item.Info.ID == profile.Info.ID {
			found = true
			if item.State.VMID != "vm-refreshed" || item.State.AuthToken != "auth-refreshed" || item.State.NotaryToken != "notary-on-close" || item.State.Cookies["hatch_sess"] != "refreshed-cookie" {
				t.Fatalf("profile state did not persist refreshed credentials: %+v", item.State)
			}
		}
	}
	if !found {
		t.Fatal("profile disappeared after state save")
	}
	activeAfter, err := state.Load()
	if err != nil {
		t.Fatal(err)
	}
	if activeAfter.VMID != activeBefore.VMID || activeAfter.Cookies["hatch_sess"] != activeBefore.Cookies["hatch_sess"] || activeAfter.CurrentSession != activeBefore.CurrentSession {
		t.Fatalf("active session changed: before %+v after %+v", activeBefore, activeAfter)
	}
	after, err := accounts.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before) {
		t.Fatalf("accounts list length changed: %d -> %d", len(before), len(after))
	}
	for i := range before {
		if after[i].ID != before[i].ID || after[i].Label != before[i].Label || after[i].Current != before[i].Current {
			t.Fatalf("accounts index metadata changed: before %+v after %+v", before, after)
		}
	}
}

func saveServeAccountsForTest(t *testing.T, labels ...string) {
	t.Helper()
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	for i, label := range labels {
		freshLogin(t, "viewer-"+label, "cookie-"+label)
		if _, err := accounts.SaveActive(label); err != nil {
			t.Fatalf("save account %d %q: %v", i, label, err)
		}
	}
}

func TestPoolFromAccountsRequiresTwoSavedAccounts(t *testing.T) {
	for _, tc := range []struct {
		name   string
		labels []string
	}{
		{name: "no accounts", labels: nil},
		{name: "one account", labels: []string{"Only"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			saveServeAccountsForTest(t, tc.labels...)

			_, err := poolFromAccounts(
				flags{values: map[string]string{}, bools: map[string]bool{}},
				func(string, string) {},
				time.Second,
			)
			if err == nil || !strings.Contains(err.Error(), "at least two saved accounts") {
				t.Fatalf("poolFromAccounts error = %v", err)
			}
		})
	}
}

func TestPoolFromAccountsBuildsLazyMembers(t *testing.T) {
	saveServeAccountsForTest(t, "Work", "Personal")

	pool, err := poolFromAccounts(
		flags{values: map[string]string{}, bools: map[string]bool{}},
		func(string, string) {},
		time.Second,
	)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	if len(pool.members) != 2 {
		t.Fatalf("members = %d, want 2", len(pool.members))
	}
	labels := map[string]bool{}
	for _, member := range pool.members {
		labels[member.label] = true
		if member.open == nil {
			t.Fatalf("member %q has no lazy opener", member.label)
		}
		if member.asker != nil {
			t.Fatalf("member %q opened before first use", member.label)
		}
	}
	if !labels["Work"] || !labels["Personal"] {
		t.Fatalf("labels = %v", labels)
	}
}

func TestPoolAskerCloseClosesOpenedMembers(t *testing.T) {
	closed := 0
	pool := newPoolAsker([]*poolMember{
		{label: "opened", close: func() { closed++ }},
		{label: "unopened"},
	})

	pool.Close()

	if closed != 1 {
		t.Fatalf("closed = %d, want 1", closed)
	}
}
