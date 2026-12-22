package muse

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Furtsy/musechat/internal/chat/chattest"
	"github.com/Furtsy/musechat/internal/hatch"
)

func newMockClient(t *testing.T, opts chattest.Options, timeout time.Duration) *Client {
	t.Helper()
	mock := chattest.Start(t, opts)
	c, err := New(WithCookie("test-cookie"), WithTimeout(timeout))
	if err != nil {
		t.Fatal(err)
	}
	c.cfg.wsURL = mock.URL()
	if err := c.ready(context.Background()); err != nil {
		t.Fatal(err)
	}
	c.svc.PollInterval = 20 * time.Millisecond
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func TestAskReturnsReplyAndStreamsDeltas(t *testing.T) {
	c := newMockClient(t, chattest.Options{}, 5*time.Second)
	var pieces []string
	reply, err := c.Ask(context.Background(), "hello mock", NewChat(), OnDelta(func(s string) { pieces = append(pieces, s) }))
	if err != nil {
		t.Fatal(err)
	}
	if reply.Text != "Hello from mock" || reply.MessageID != "assistant-1" || reply.SessionID == "" {
		t.Fatalf("reply = %+v", reply)
	}
	if strings.Join(pieces, "") != reply.Text {
		t.Fatalf("deltas %q do not add up to %q", pieces, reply.Text)
	}
	again, err := c.Ask(context.Background(), "hello mock", InSession(reply.SessionID))
	if err == nil && again.SessionID != reply.SessionID {
		t.Fatalf("session changed: %q != %q", again.SessionID, reply.SessionID)
	}
}

func TestChatsAndHistory(t *testing.T) {
	c := newMockClient(t, chattest.Options{
		Sessions: []any{
			map[string]any{"session_id": "old", "title": "Old", "updated_at": "2026-01-01T10:00:00Z"},
			map[string]any{"session_id": "new", "title": "New", "updated_at": "2026-02-01T10:00:00Z"},
		},
		StaticHistory: []any{
			map[string]any{"message_id": "u1", "event_name": "message.user", "display_text": "hi", "created_at": "2026-01-01T10:00:00Z"},
			map[string]any{"message_id": "a1", "event_name": "message.assistant", "display_text": "hello"},
			map[string]any{"message_id": "x", "event_name": "tool.call", "display_text": "ignored"},
		},
	}, 5*time.Second)
	chats, err := c.Chats(context.Background())
	if err != nil || len(chats) != 2 || chats[0].ID != "new" || chats[0].UpdatedAt.IsZero() {
		t.Fatalf("chats = %+v err=%v", chats, err)
	}
	messages, err := c.History(context.Background(), "old")
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 2 || messages[0].Role != "user" || messages[0].Time.IsZero() || messages[1].Text != "hello" {
		t.Fatalf("messages = %+v", messages)
	}
	if c.st.CurrentSession == "old" {
		t.Fatal("History changed the current chat")
	}
}

func TestAskTimeoutMapsToErrTimeout(t *testing.T) {
	c := newMockClient(t, chattest.Options{AckID: "user-new", StaticHistory: []any{
		map[string]any{"message_id": "user-old", "event_name": "message.user", "display_text": "q"},
		map[string]any{"message_id": "assistant-old", "event_name": "message.assistant", "display_text": "old"},
	}}, 300*time.Millisecond)
	_, err := c.Ask(context.Background(), "q")
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("err = %v", err)
	}
}

func TestAskHonoursCancelledContext(t *testing.T) {
	c := newMockClient(t, chattest.Options{}, 5*time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.Ask(ctx, "x"); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

func TestClosedClient(t *testing.T) {
	c := newMockClient(t, chattest.Options{}, time.Second)
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if err := c.Close(); err != nil {
		t.Fatal("second Close failed")
	}
	if _, err := c.Chats(context.Background()); !errors.Is(err, ErrClosed) {
		t.Fatalf("err = %v", err)
	}
}

func TestNewCredentials(t *testing.T) {
	if _, err := New(WithStateDir(t.TempDir())); !errors.Is(err, ErrNotLoggedIn) {
		t.Fatalf("empty state dir: %v", err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, sessionFile), []byte(`{"cookies":{"hatch_sess":"abc"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := New(WithStateDir(dir))
	if err != nil || c.st.Cookies[sessionCookie] != "abc" {
		t.Fatalf("saved session not loaded: %v", err)
	}
	c, err = New(WithCookie("hatch_sess=zzz; other=1"))
	if err != nil || c.st.Cookies[sessionCookie] != "zzz" {
		t.Fatalf("cookie header not parsed: %v", err)
	}
}

func TestWrapError(t *testing.T) {
	cases := []struct {
		err  error
		want error
	}{
		{hatch.ErrNotLoggedIn, ErrNotLoggedIn},
		{hatch.ErrSessionInvalid, ErrSessionExpired},
		{&hatch.HTTPError{Status: 401}, ErrSessionExpired},
		{&hatch.TimeoutError{Message: "slow"}, ErrTimeout},
		{fmt.Errorf("w: %w", context.DeadlineExceeded), ErrTimeout},
	}
	for _, tc := range cases {
		got := wrapError(tc.err)
		if !errors.Is(got, tc.want) || !errors.Is(got, tc.err) {
			t.Errorf("wrapError(%v) = %v, want %v", tc.err, got, tc.want)
		}
	}
	plain := errors.New("boom")
	if !errors.Is(wrapError(plain), plain) || wrapError(nil) != nil {
		t.Error("unrelated errors must pass through")
	}
	if errors.Is(wrapError(context.Canceled), ErrTimeout) {
		t.Error("cancellation is not a timeout")
	}
}

func TestCloseCancelsInFlightAsk(t *testing.T) {
	c := newMockClient(t, chattest.Options{AckID: "user-new", StaticHistory: []any{
		map[string]any{"message_id": "user-old", "event_name": "message.user", "display_text": "q"},
		map[string]any{"message_id": "assistant-old", "event_name": "message.assistant", "display_text": "old"},
	}}, 60*time.Second)
	errc := make(chan error, 1)
	go func() {
		_, err := c.Ask(context.Background(), "q")
		errc <- err
	}()
	waitInFlight(t, c)
	start := time.Now()
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-errc:
		if !errors.Is(err, ErrClosed) {
			t.Fatalf("err = %v, want ErrClosed", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Ask still running after Close")
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("Close took %v", elapsed)
	}
}

func TestOnDeltaRunsOutsideClientLock(t *testing.T) {
	c := newMockClient(t, chattest.Options{}, 5*time.Second)
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	errc := make(chan error, 1)
	go func() {
		_, err := c.Ask(context.Background(), "hello mock", NewChat(), OnDelta(func(string) {
			once.Do(func() { close(started) })
			<-release
		}))
		errc <- err
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("callback never ran")
	}
	slotCtx, cancelSlot := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelSlot()
	if err := c.acquire(slotCtx); err != nil {
		t.Fatal("client lock still held while OnDelta is blocked")
	}
	c.release()
	close(release)
	if err := <-errc; err != nil {
		t.Fatal(err)
	}
}

func TestChatsHonoursContext(t *testing.T) {
	c := newMockClient(t, chattest.Options{}, 5*time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.svc.ListSessionsContext(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("ListSessionsContext err = %v", err)
	}
	if _, err := c.Chats(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Chats err = %v", err)
	}
}

func TestContextErrorsAreWrappedOnce(t *testing.T) {
	c := newMockClient(t, chattest.Options{}, time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), time.Nanosecond)
	defer cancel()
	<-ctx.Done()
	if err := c.ready(ctx); errors.Is(err, ErrTimeout) {
		t.Fatalf("ready wrapped %v itself; withService maps errors once", err)
	}
	_, err := c.Chats(ctx)
	if !errors.Is(err, ErrTimeout) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want ErrTimeout wrapping DeadlineExceeded", err)
	}
	if n := strings.Count(err.Error(), ErrTimeout.Error()); n != 1 {
		t.Fatalf("err = %q has the %q prefix %d times, want once", err, ErrTimeout, n)
	}
}

func TestParseCookie(t *testing.T) {
	cases := []struct{ in, want string }{
		{"abc", "abc"},
		{"  abc==  ", "abc=="},
		{"a=b=c", "a=b=c"},
		{"hatch_sess=zzz; other=1", "zzz"},
		{"other=1; hatch_sess=zzz", "zzz"},
		{"hatch_sess=zzz", "zzz"},
	}
	for _, tc := range cases {
		if got := parseCookie(tc.in)[sessionCookie]; got != tc.want {
			t.Errorf("parseCookie(%q)[hatch_sess] = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// A call waiting behind a slow one must honour its own context, not the slow
// call's duration.
func TestWaitingCallHonoursItsOwnContext(t *testing.T) {
	c := newMockClient(t, chattest.Options{HistoryDelay: 700 * time.Millisecond}, 5*time.Second)
	slow := make(chan error, 1)
	go func() {
		_, err := c.Ask(context.Background(), "slow", NewChat())
		slow <- err
	}()
	waitInFlight(t, c)

	short, cancelShort := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancelShort()
	start := time.Now()
	if _, err := c.Chats(short); !errors.Is(err, ErrTimeout) {
		t.Fatalf("Chats err = %v, want ErrTimeout", err)
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.History(cancelled, ""); !errors.Is(err, context.Canceled) {
		t.Fatalf("History err = %v, want Canceled", err)
	}
	if _, err := c.Ask(cancelled, "x"); !errors.Is(err, context.Canceled) {
		t.Fatalf("Ask err = %v, want Canceled", err)
	}
	if took := time.Since(start); took > 400*time.Millisecond {
		t.Fatalf("waiting calls took %v; they were held up by the slow call", took)
	}
	if err := <-slow; err != nil {
		t.Fatalf("slow call: %v", err)
	}
}

func TestCloseReleasesWaitingCall(t *testing.T) {
	c := newMockClient(t, chattest.Options{HistoryDelay: 2 * time.Second}, 10*time.Second)
	first := make(chan error, 1)
	go func() { _, err := c.Ask(context.Background(), "slow", NewChat()); first <- err }()
	waitInFlight(t, c)
	second := make(chan error, 1)
	go func() { _, err := c.Chats(context.Background()); second <- err }()
	time.Sleep(50 * time.Millisecond)
	start := time.Now()
	_ = c.Close()
	for _, ch := range []chan error{first, second} {
		if err := <-ch; !errors.Is(err, ErrClosed) {
			t.Fatalf("err = %v, want ErrClosed", err)
		}
	}
	if took := time.Since(start); took > time.Second {
		t.Fatalf("Close took %v", took)
	}
}

// Close must abort a connect that is still handshaking.
func TestCloseAbortsConnectInProgress(t *testing.T) {
	mock := chattest.Start(t, chattest.Options{HandshakeDelay: 3 * time.Second})
	c, err := New(WithCookie("test-cookie"), WithTimeout(10*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	c.cfg.wsURL = mock.URL()
	errc := make(chan error, 1)
	go func() { _, err := c.Ask(context.Background(), "x"); errc <- err }()
	waitInFlight(t, c)
	start := time.Now()
	_ = c.Close()
	if err := <-errc; !errors.Is(err, ErrClosed) {
		t.Fatalf("err = %v, want ErrClosed", err)
	}
	if took := time.Since(start); took > time.Second {
		t.Fatalf("Close/abort took %v", took)
	}
}

// An explicitly empty option must never fall back to the saved CLI session, or
// an unset environment variable would run as the developer's own account.
func TestEmptyOptionsDoNotUseSavedSession(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, sessionFile), []byte(`{"cookies":{"hatch_sess":"saved"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MUSE_STATE_DIR", dir)
	if c, err := New(); err != nil || c.st.Cookies[sessionCookie] != "saved" {
		t.Fatalf("default session should load: %v", err)
	}
	for name, opt := range map[string]Option{
		"empty cookie":    WithCookie(""),
		"blank cookie":    WithCookie("  \t"),
		"empty state dir": WithStateDir(""),
	} {
		if _, err := New(opt); !errors.Is(err, ErrNotLoggedIn) {
			t.Errorf("%s: err = %v, want ErrNotLoggedIn", name, err)
		}
	}
}

func TestAskRejectsConflictingOptions(t *testing.T) {
	c, err := New(WithCookie("abc"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	if _, err := c.Ask(context.Background(), "hi", InSession("s1"), NewChat()); !errors.Is(err, ErrConflictingOptions) {
		t.Fatalf("err = %v, want ErrConflictingOptions", err)
	}
}

func TestAPIErrorExposesStatus(t *testing.T) {
	err := wrapError(&hatch.HTTPError{Status: 503, Method: "GET", Path: "/x"})
	var api *APIError
	if !errors.As(err, &api) || api.Status != 503 {
		t.Fatalf("err = %v, want *APIError with status 503", err)
	}
	expired := wrapError(&hatch.HTTPError{Status: 401, Method: "GET", Path: "/x"})
	if !errors.Is(expired, ErrSessionExpired) || !errors.As(expired, &api) || api.Status != 401 {
		t.Fatalf("401 err = %v, want ErrSessionExpired and *APIError", expired)
	}
}

// waitInFlight blocks until a call holds the client's call slot, so a test can
// close the client while that call is genuinely running.
func waitInFlight(t *testing.T, c *Client) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); len(c.sem) == 0; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("no call became in flight")
		}
	}
}

func TestWithHTTPClientSetsTransport(t *testing.T) {
	rt := http.DefaultTransport
	c, err := New(WithCookie("abc"), WithHTTPClient(&http.Client{Transport: rt}))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	if c.cfg.transport != rt {
		t.Fatal("the transport was not kept")
	}
	if _, err := New(WithCookie("abc"), WithHTTPClient(nil)); err != nil {
		t.Fatalf("a nil client must be ignored: %v", err)
	}
}
