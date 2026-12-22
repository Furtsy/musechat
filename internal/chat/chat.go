// Package chat implements the high-level chat flow: send to /chat/stream,
// then poll /chat/history until the assistant's answer is stable.
package chat

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/Furtsy/musechat/internal/hatch"
	"github.com/Furtsy/musechat/internal/id"
	"github.com/Furtsy/musechat/internal/state"
	"github.com/Furtsy/musechat/internal/textutil"
)

const (
	defaultTimeout      = 90 * time.Second
	defaultPollInterval = 800 * time.Millisecond
	quickAckTimeout     = 4 * time.Second
	ackRequestTimeout   = 30 * time.Second
	minHistoryTimeout   = time.Second
	maxHistoryTimeout   = 6 * time.Second
	stableReads         = 3
	pollHistoryLimit    = 50
	defaultHistoryLimit = 30
	errorDetailLimit    = 400
	streamPath          = "/chat/stream"
	subscribePath       = "/chat/subscribe"
	fastPollWait        = 200 * time.Millisecond
	// A VM that was idle answers 502 startup_not_ready for a while after it
	// wakes. The prompt was refused, not processed, so sending it again is safe.
	startupRetryWindow = 45 * time.Second
	defaultStartupWait = 2 * time.Second
)

var capabilities = []string{
	"chat_cancel",
	"delta_stream",
	"custom_reactions",
	"custom_reactions_facebook_thumbs_up_v1",
}

// Service owns chat state and talks to a Hatch client.
type Service struct {
	Client       *hatch.Client
	State        *state.State
	Log          func(string, string)
	Timeout      time.Duration
	PollInterval time.Duration
	// StartupWait is the pause between attempts while the VM is still starting.
	StartupWait time.Duration
	// StartupRetryWindow bounds how long startup_not_ready is retried.
	StartupRetryWindow time.Duration
	// QuickAckWait is how long to wait for the stream acknowledgement before
	// polling history; the acknowledgement is still read later.
	QuickAckWait time.Duration
	NodeID       string
}

type ackResult struct {
	response *hatch.Response
	err      error
}

// ackTracker records the single /chat/stream acknowledgement as soon as it
// arrives, so the subscription hint can use its message id without waiting for
// a history poll to return.
type ackTracker struct {
	mu       sync.Mutex
	id       string
	received bool
	err      error
	soft     bool
	done     chan struct{}
	sub      *subscription
}

func newAckTracker(sub *subscription) *ackTracker {
	return &ackTracker{done: make(chan struct{}), sub: sub}
}

func (t *ackTracker) apply(res ackResult) {
	var ackID, ackSession string
	notifySub := false
	first := false
	t.mu.Lock()
	if !t.received {
		first = true
		t.received = true
		switch {
		case res.err != nil:
			if isHTTPFailure(res.err) {
				t.err = res.err
			} else {
				t.soft = true
			}
		case res.response != nil:
			if statusErr := ackStatusError(res.response); statusErr != nil {
				t.err = statusErr
			} else {
				ack := parseAck(res.response)
				ackID = ackMessageID(ack)
				ackSession = ackSessionID(ack)
				t.id = ackID
				notifySub = true
			}
		}
	}
	t.mu.Unlock()
	if notifySub && t.sub != nil {
		t.sub.SetAck(ackID, ackSession)
	}
	if first {
		close(t.done)
	}
}

func (t *ackTracker) snapshot() (id string, received bool, err error, soft bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.id, t.received, t.err, t.soft
}

// New creates a chat service and ensures a stable client node id.
func New(client *hatch.Client, st *state.State, timeout time.Duration, log func(string, string)) *Service {
	if log == nil {
		log = func(string, string) {}
	}
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	nodeID := st.NodeID
	if nodeID == "" {
		nodeID = id.New()
		st.NodeID = nodeID
	}
	return &Service{Client: client, State: st, Log: log, Timeout: timeout, PollInterval: defaultPollInterval, StartupWait: defaultStartupWait, StartupRetryWindow: startupRetryWindow, QuickAckWait: quickAckTimeout, NodeID: nodeID}
}

// Send sends a prompt and polls history until a stable assistant answer
// appears. It returns the reply text, the reply message id and the session id.
func (s *Service) Send(prompt, sessionID string, newSession bool) (string, string, string, error) {
	return s.SendStream(context.Background(), prompt, sessionID, newSession, nil)
}

// SendStream is SendContext that also calls onPartial with the full reply text
// each time a poll sees it change. The final text may arrive in one call.
func (s *Service) SendStream(ctx context.Context, prompt, sessionID string, newSession bool, onPartial func(string)) (string, string, string, error) {
	activeID := s.EnsureSession(newSession, sessionID)
	s.TouchSession(activeID, prompt)
	s.Log(fmt.Sprintf("Sending to session %s...", activeID), "verbose")

	// A VM that is still booting refuses the prompt, quickly or after a
	// while. A refused prompt was not taken, so it is safe to send again.
	retryWindow := s.StartupRetryWindow
	if retryWindow <= 0 {
		retryWindow = startupRetryWindow
	}
	retryUntil := time.Now().Add(min(retryWindow, s.Timeout))
	for {
		text, replyID, err := s.sendOnce(ctx, prompt, activeID, onPartial)
		if err == nil {
			s.TouchSession(activeID, "")
			return text, replyID, activeID, nil
		}
		if !isStartupNotReady(err) || time.Now().Add(s.StartupWait).After(retryUntil) {
			return "", "", "", err
		}
		s.Log("Muse is still starting; retrying...", "verbose")
		select {
		case <-ctx.Done():
			return "", "", "", ctx.Err()
		case <-time.After(s.StartupWait):
		}
	}
}

// sendOnce posts the prompt and polls history for the reply. History polling
// starts immediately instead of blocking on the stream acknowledgement; a live
// /chat/subscribe hint only improves partial updates, never the final answer.
func (s *Service) sendOnce(ctx context.Context, prompt, sessionID string, onPartial func(string)) (string, string, error) {
	requestTimeout := min(ackRequestTimeout, s.Timeout)
	ackCtx, cancelAck := context.WithTimeout(ctx, requestTimeout)
	sink := newPartialSink(onPartial)
	sub := s.startSubscription(ctx, sessionID, sink)
	defer sub.Stop()

	// Capture which matching user messages already exist before posting this
	// prompt. Without it, a missing acknowledgement id would make a repeated
	// prompt match the previous exchange while the new user event is not
	// stored yet. This adds one history request to the send path.
	baseline, err := s.baselineForPrompt(ctx, sessionID, prompt)
	if err != nil {
		cancelAck()
		return "", "", err
	}
	ackCh, posted := s.postPrompt(ackCtx, prompt, sessionID, requestTimeout)
	// The background post must be over before we return: it can still touch
	// the client (connect, send) and the caller releases its lock on return.
	defer func() {
		cancelAck()
		<-posted
	}()
	return s.pollReply(ctx, ackCh, sessionID, prompt, sink, sub, baseline)
}

// baselineForPrompt reads history before the prompt is posted. A failure is
// tolerated (the returned baseline is unknown, which disables prompt-only
// matching) except for cancellation, authentication failures and rate limiting.
func (s *Service) baselineForPrompt(ctx context.Context, sessionID, prompt string) (userEventBaseline, error) {
	timeout := min(maxHistoryTimeout, max(minHistoryTimeout, s.Timeout))
	body, err := s.Client.JSONRequestContext(ctx, "GET", historyPath(pollHistoryLimit, sessionID), nil, timeout)
	if err != nil {
		if ctx.Err() != nil {
			return userEventBaseline{}, ctx.Err()
		}
		if isAuthFailure(err) || isRateLimited(err) {
			return userEventBaseline{}, err
		}
		s.Log(fmt.Sprintf("Baseline history poll failed (%v); continuing.", err), "verbose")
		return userEventBaseline{}, nil
	}
	return captureUserEventBaseline(HistoryEvents(body), prompt), nil
}

// postPrompt sends the prompt in the background: the stream endpoint may hold
// the request open, while the answer is read from history.
func (s *Service) postPrompt(ctx context.Context, prompt, sessionID string, timeout time.Duration) (<-chan ackResult, <-chan struct{}) {
	body := map[string]any{
		"message":      prompt,
		"node_id":      s.NodeID,
		"capabilities": capabilities,
		"timezone":     timezone(),
		"session_id":   sessionID,
		"metadata":     map[string]any{"thread_is_dictation_used": false},
	}
	ackCh := make(chan ackResult, 1)
	posted := make(chan struct{})
	go func() {
		defer close(posted)
		response, err := s.Client.RequestContext(ctx, "POST", streamPath, body, nil, 0, timeout)
		ackCh <- ackResult{response: response, err: err}
	}()
	return ackCh, posted
}

// pollReply polls history until the same reply text is read stableReads times
// in a row. The first history request starts right away while a background
// goroutine watches the acknowledgement: once it names the new user message the
// reply is matched by id. Until the ack settles, a reply located only by prompt
// text is not counted, so an older exchange with the same prompt cannot be
// returned.
func (s *Service) pollReply(ctx context.Context, ackCh <-chan ackResult, sessionID, prompt string, sink *partialSink, sub *subscription, baseline userEventBaseline) (text, replyID string, err error) {
	deadline := time.Now().Add(s.Timeout)
	baseInterval := s.PollInterval
	if baseInterval <= 0 {
		baseInterval = defaultPollInterval
	}
	fastInterval := min(fastPollWait, baseInterval)
	quickWindow := min(s.QuickAckWait, s.Timeout)
	if quickWindow <= 0 {
		quickWindow = min(quickAckTimeout, s.Timeout)
	}
	ackDeadline := time.Now().Add(quickWindow)
	quickExpired := false
	quickLogged := false
	softLogged := false

	tracker := newAckTracker(sub)
	stopWatch := make(chan struct{})
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		select {
		case res := <-ackCh:
			tracker.apply(res)
		case <-stopWatch:
		}
	}()
	defer func() {
		close(stopWatch)
		<-watchDone
	}()

	readAck := func() (ackID string, received bool, ackErr error) {
		id, got, ackErr, soft := tracker.snapshot()
		if ackErr != nil {
			return id, got, ackErr
		}
		if soft && !softLogged {
			softLogged = true
			s.Log("No quick stream acknowledgement; polling history instead.", "verbose")
		}
		if !got && !quickExpired && !time.Now().Before(ackDeadline) {
			quickExpired = true
			if !quickLogged {
				quickLogged = true
				s.Log("No quick stream acknowledgement; polling history instead.", "verbose")
			}
		}
		return id, got, nil
	}

	previous := ""
	stable := 0
	wait := fastInterval
	for time.Now().Before(deadline) {
		if err := ctx.Err(); err != nil {
			return "", "", err
		}
		if _, _, ackErr := readAck(); ackErr != nil {
			return "", "", ackErr
		}

		historyBody, histErr := s.Client.JSONRequestContext(ctx, "GET", historyPath(pollHistoryLimit, sessionID), nil,
			clamp(time.Until(deadline), minHistoryTimeout, maxHistoryTimeout))
		// The acknowledgement may have arrived while history was in flight.
		ackID, received, ackErr := readAck()
		if ackErr != nil {
			return "", "", ackErr
		}
		useAck := received || quickExpired

		if histErr != nil {
			if ctx.Err() != nil {
				return "", "", ctx.Err()
			}
			if isAuthFailure(histErr) || isRateLimited(histErr) {
				return "", "", histErr
			}
			s.Log(fmt.Sprintf("History poll failed (%v); retrying...", histErr), "verbose")
			wait = nextPollWait(wait, baseInterval)
		} else if useAck {
			if reply := findReply(HistoryEvents(historyBody), ackID, prompt, baseline); reply != nil {
				replyText := strings.TrimSpace(reply.Text)
				if replyText == previous {
					stable++
				} else {
					previous = replyText
					stable = 1
					if sink != nil {
						sink.Emit(replyText)
					}
				}
				if stable >= stableReads {
					return replyText, reply.ID, nil
				}
				if sub != nil && sub.Terminal() {
					// The stored conversation finished; confirm the tail quickly.
					wait = fastInterval
				} else {
					// A silent pause can look like a finished reply. Keep the
					// original steady cadence for confirmation reads unless the
					// stream event told us the turn is over.
					wait = baseInterval
				}
			} else if sub != nil && sub.Terminal() {
				// Stored conversation finished; confirm the tail quickly.
				wait = fastInterval
			} else {
				wait = nextPollWait(wait, baseInterval)
			}
		} else {
			// Still waiting for the acknowledgement; keep polling history and
			// wake as soon as the ack tracker settles.
			wait = fastInterval
		}
		var ackWake <-chan struct{}
		if !received {
			ackWake = tracker.done
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return "", "", ctx.Err()
		case <-ackWake:
			timer.Stop()
		case <-timer.C:
		}
	}
	return "", "", &hatch.TimeoutError{Message: fmt.Sprintf("Muse did not answer within %ds. The reply may still arrive - try `musechat history`", int(s.Timeout.Seconds()))}
}

// nextPollWait ramps the idle poll interval (200ms, 400ms, 800ms...) up to the
// configured PollInterval, which can be lowered to keep tests or fast configs
// snappy.
func nextPollWait(current, base time.Duration) time.Duration {
	if current <= 0 {
		current = fastPollWait
	}
	next := current * 2
	if next > base {
		next = base
	}
	return next
}

func ackStatusError(response *hatch.Response) error {
	if response == nil || (response.Status >= http.StatusOK && response.Status < http.StatusMultipleChoices) {
		return nil
	}
	return &hatch.HTTPError{Status: response.Status, Method: "POST", Path: streamPath, Detail: firstN(response.Text, errorDetailLimit)}
}

func isHTTPFailure(err error) bool {
	var httpErr *hatch.HTTPError
	return errors.As(err, &httpErr) && httpErr.Status >= http.StatusBadRequest
}

// isStartupNotReady reports the VM's refusal to take a prompt while it is
// still booting.
func isStartupNotReady(err error) bool {
	var httpErr *hatch.HTTPError
	return errors.As(err, &httpErr) && (httpErr.Status == http.StatusBadGateway || httpErr.Status == http.StatusServiceUnavailable) &&
		strings.Contains(httpErr.Detail, "startup_not_ready")
}

func isAuthFailure(err error) bool {
	var httpErr *hatch.HTTPError
	return errors.As(err, &httpErr) && hatch.IsAuthRejected(httpErr.Status)
}

// isRateLimited reports a 429. Polling stops on it rather than pressing on.
func isRateLimited(err error) bool {
	var httpErr *hatch.HTTPError
	return errors.As(err, &httpErr) && httpErr.Status == http.StatusTooManyRequests
}

func historyPath(limit int, sessionID string) string {
	return fmt.Sprintf("/chat/history?limit=%d&session_id=%s", limit, url.QueryEscape(sessionID))
}

// History returns normalised events for the active chat.
func (s *Service) History(sessionID string, limit int) ([]Event, error) {
	return s.HistoryContext(context.Background(), sessionID, limit)
}

// HistoryContext is History with a caller-controlled cancellation context.
func (s *Service) HistoryContext(ctx context.Context, sessionID string, limit int) ([]Event, error) {
	activeID := s.EnsureSession(false, sessionID)
	if limit <= 0 {
		limit = defaultHistoryLimit
	}
	body, err := s.Client.JSONRequestContext(ctx, "GET", historyPath(limit, activeID), nil, 0)
	if err != nil {
		return nil, err
	}
	return normaliseAll(HistoryEvents(body)), nil
}

func timezone() string {
	if value := os.Getenv("TZ"); value != "" {
		return value
	}
	name := time.Now().Location().String()
	if name == "" || name == "Local" {
		return "UTC"
	}
	return name
}

func clamp(value, low, high time.Duration) time.Duration {
	return max(low, min(value, high))
}

func firstN(text string, n int) string {
	runes := []rune(textutil.Safe(text))
	if len(runes) <= n {
		return string(runes)
	}
	return string(runes[:n])
}
