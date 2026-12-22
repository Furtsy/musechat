package chat_test

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Furtsy/musechat/internal/chat"
	"github.com/Furtsy/musechat/internal/chat/chattest"
	"github.com/Furtsy/musechat/internal/hatch"
	"github.com/Furtsy/musechat/internal/httpx"
	"github.com/Furtsy/musechat/internal/state"
)

func newClient(t *testing.T, mock *chattest.Server, timeout time.Duration) (*hatch.Client, *state.State, *chat.Service) {
	t.Helper()
	st := &state.State{Cookies: map[string]string{}}
	client := hatch.NewWithURL(st, httpx.New(nil, ""), mock.URL(), timeout, nil)
	if err := client.Connect(); err != nil {
		t.Fatal(err)
	}
	service := chat.New(client, st, timeout, nil)
	service.PollInterval = 20 * time.Millisecond
	return client, st, service
}

func TestEncryptedRequestAndHTTPError(t *testing.T) {
	mock := chattest.Start(t, chattest.Options{})
	client, _, _ := newClient(t, mock, 5*time.Second)
	defer client.Close()
	body, err := client.JSONRequestContext(context.Background(), "GET", "/model", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	data := body.(map[string]any)
	if data["model"] != "mock-model" {
		t.Fatalf("model = %#v", data["model"])
	}
	_, err = client.JSONRequestContext(context.Background(), "GET", "/nope", nil, 0)
	if err == nil {
		t.Fatal("404 request did not fail")
	}
	httpErr := new(hatch.HTTPError)
	if !errors.As(err, &httpErr) || httpErr.Status != 404 {
		t.Fatalf("error = %#v", err)
	}
}

func TestLargeRequestUsesOneChunkedMessage(t *testing.T) {
	mock := chattest.Start(t, chattest.Options{})
	client, _, _ := newClient(t, mock, 5*time.Second)
	defer client.Close()
	text := strings.Repeat("x", 120_000)
	body, err := client.JSONRequestContext(context.Background(), "POST", "/echo", map[string]any{"text": text}, 0)
	if err != nil {
		t.Fatal(err)
	}
	got := body.(map[string]any)["text"].(string)
	if len(got) != len(text) || got != text {
		t.Fatalf("echo length = %d, want %d", len(got), len(text))
	}
}

func TestConcurrentRequestsShareTheCipherSafely(t *testing.T) {
	mock := chattest.Start(t, chattest.Options{})
	client, _, _ := newClient(t, mock, 5*time.Second)
	defer client.Close()
	var wait sync.WaitGroup
	errs := make(chan error, 8)
	for index := 0; index < 8; index++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			body, err := client.JSONRequestContext(context.Background(), "GET", "/model", nil, 0)
			if err != nil {
				errs <- err
				return
			}
			if body.(map[string]any)["model"] != "mock-model" {
				errs <- err
			}
		}()
	}
	wait.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestClientReconnectsAfterClose(t *testing.T) {
	mock := chattest.Start(t, chattest.Options{})
	client, _, _ := newClient(t, mock, 5*time.Second)
	mock.CloseConn()
	deadline := time.Now().Add(2 * time.Second)
	for client.Connected() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if client.Connected() {
		t.Fatal("client did not observe the dropped connection")
	}
	response, err := client.RequestContext(context.Background(), "GET", "/model", nil, nil, 0, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if response.Status != 200 {
		t.Fatalf("status = %d", response.Status)
	}
	response, err = client.RequestContext(context.Background(), "GET", "/model", nil, nil, 0, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if response.Status != 200 {
		t.Fatalf("second status = %d", response.Status)
	}
	client.Close()
	if _, err := client.RequestContext(context.Background(), "GET", "/model", nil, nil, 0, time.Second); err == nil {
		t.Fatal("request after Close unexpectedly reconnected")
	}
}

func TestChatSendAndPoll(t *testing.T) {
	mock := chattest.Start(t, chattest.Options{})
	client, st, service := newClient(t, mock, 5*time.Second)
	defer client.Close()
	text, messageID, sessionID, err := service.Send("hello mock", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if text != "Hello from mock" || messageID != "assistant-1" || sessionID != st.CurrentSession {
		t.Fatalf("result = %q %q %q", text, messageID, sessionID)
	}
}

func TestChatRejectsHTTPError(t *testing.T) {
	mock := chattest.Start(t, chattest.Options{FailStream: true})
	client, _, service := newClient(t, mock, 2*time.Second)
	defer client.Close()
	_, _, _, err := service.Send("this must fail", "", false)
	if err == nil {
		t.Fatal("send unexpectedly succeeded")
	}
	httpErr := new(hatch.HTTPError)
	if !errors.As(err, &httpErr) || httpErr.Status != 500 {
		t.Fatalf("error = %#v", err)
	}
}

func TestChatDoesNotReturnOldReply(t *testing.T) {
	mock := chattest.Start(t, chattest.Options{
		AckID: "user-new",
		StaticHistory: []any{
			map[string]any{"message_id": "user-old", "event_name": "message.user", "display_text": "an older question"},
			map[string]any{"message_id": "assistant-old", "event_name": "message.assistant", "display_text": "an older answer"},
		},
	})
	client, _, service := newClient(t, mock, 350*time.Millisecond)
	defer client.Close()
	_, _, _, err := service.Send("a brand new question", "", false)
	if err == nil || !strings.Contains(err.Error(), "did not answer") {
		t.Fatalf("error = %v", err)
	}
}

func TestChatDoesNotCrossIntoAnotherPrompt(t *testing.T) {
	mock := chattest.Start(t, chattest.Options{
		AckID: "user-1",
		StaticHistory: []any{
			map[string]any{"message_id": "user-1", "event_name": "message.user", "display_text": "my question"},
			map[string]any{"message_id": "user-2", "event_name": "message.user", "display_text": "someone else"},
			map[string]any{"message_id": "assistant-other", "event_name": "message.assistant", "display_text": "wrong answer"},
		},
	})
	client, _, service := newClient(t, mock, 350*time.Millisecond)
	defer client.Close()
	_, _, _, err := service.Send("my question", "", false)
	if err == nil || !strings.Contains(err.Error(), "did not answer") {
		t.Fatalf("error = %v", err)
	}
}

func TestChatDoesNotReuseSamePromptOldReply(t *testing.T) {
	mock := chattest.Start(t, chattest.Options{
		AckID: "user-new",
		StaticHistory: []any{
			map[string]any{"message_id": "user-old", "event_name": "message.user", "display_text": "same question"},
			map[string]any{"message_id": "assistant-old", "event_name": "message.assistant", "display_text": "old answer"},
		},
	})
	client, _, service := newClient(t, mock, 350*time.Millisecond)
	defer client.Close()
	_, _, _, err := service.Send("same question", "", false)
	if err == nil || !strings.Contains(err.Error(), "did not answer") {
		t.Fatalf("error = %v", err)
	}
}

func newUnconnected(mock *chattest.Server, timeout time.Duration) (*hatch.Client, *chat.Service) {
	st := &state.State{Cookies: map[string]string{}}
	client := hatch.NewWithURL(st, httpx.New(nil, ""), mock.URL(), timeout, nil)
	service := chat.New(client, st, timeout, nil)
	service.PollInterval = 20 * time.Millisecond
	return client, service
}

func TestConnectContextAbortsHandshake(t *testing.T) {
	mock := chattest.Start(t, chattest.Options{HandshakeDelay: 3 * time.Second})
	client, _ := newUnconnected(mock, 10*time.Second)
	defer client.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := client.ConnectContext(ctx); !errors.Is(err, context.DeadlineExceeded) {
		var netErr net.Error
		if !errors.As(err, &netErr) || !netErr.Timeout() {
			t.Fatalf("err = %v, want DeadlineExceeded or a network timeout", err)
		}
	}
	if took := time.Since(start); took > time.Second || client.Connected() {
		t.Fatalf("took %v, connected=%v", took, client.Connected())
	}
}

func TestCloseAbortsConnect(t *testing.T) {
	mock := chattest.Start(t, chattest.Options{HandshakeDelay: 3 * time.Second})
	client, _ := newUnconnected(mock, 10*time.Second)
	errc := make(chan error, 1)
	go func() { errc <- client.Connect() }()
	time.Sleep(150 * time.Millisecond)
	start := time.Now()
	client.Close()
	if err := <-errc; err == nil {
		t.Fatal("Connect succeeded after Close")
	}
	if took := time.Since(start); took > time.Second || client.Connected() {
		t.Fatalf("took %v, connected=%v", took, client.Connected())
	}
}

// A request cancelled while it is still connecting must never be transmitted.
func TestRequestCancelledDuringConnectSendsNothing(t *testing.T) {
	mock := chattest.Start(t, chattest.Options{HandshakeDelay: 400 * time.Millisecond})
	client, _ := newUnconnected(mock, 10*time.Second)
	defer client.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := client.RequestContext(ctx, "POST", "/chat/stream", map[string]any{"message": "x"}, nil, 0, 0); err == nil {
		t.Fatal("cancelled request succeeded")
	}
	time.Sleep(700 * time.Millisecond) // past the server's handshake delay
	if n := mock.PromptCount(); n != 0 || client.Connected() {
		t.Fatalf("prompts transmitted = %d, connected = %v", n, client.Connected())
	}
}

// SendStream cancelled mid-connect must return promptly, leave no background
// post behind, and transmit nothing: a call issued right after starts clean.
func TestSendStreamCancelThenImmediateCallTransmitsOnePrompt(t *testing.T) {
	mock := chattest.Start(t, chattest.Options{HandshakeDelay: 400 * time.Millisecond})
	client, service := newUnconnected(mock, 10*time.Second)
	defer client.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, _, _, err := service.SendStream(ctx, "first", "", true, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want DeadlineExceeded", err)
	}
	if took := time.Since(start); took > 300*time.Millisecond {
		t.Fatalf("SendStream returned after %v; it ignored ctx", took)
	}
	if client.Connected() {
		t.Fatal("background post connected the client after SendStream returned")
	}
	if _, _, _, err := service.SendStream(context.Background(), "second", "", true, nil); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if n := mock.PromptCount(); n != 1 {
		t.Fatalf("prompts transmitted = %d, want exactly 1 (the second)", n)
	}
}

func TestListSessionsOrderIsStableForUndatedChats(t *testing.T) {
	mock := chattest.Start(t, chattest.Options{})
	client, st, service := newClient(t, mock, 5*time.Second)
	defer client.Close()
	for _, id := range []string{"h", "c", "f", "a", "g", "b", "e", "d"} {
		st.Sessions = append(st.Sessions, state.Session{SessionID: id, Title: id})
	}
	first, err := service.ListSessions()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 30; i++ {
		again, err := service.ListSessions()
		if err != nil {
			t.Fatal(err)
		}
		for j := range first {
			if first[j].SessionID != again[j].SessionID {
				t.Fatalf("run %d: position %d changed from %q to %q", i, j, first[j].SessionID, again[j].SessionID)
			}
		}
	}
}

func TestSendRetriesWhileTheVMIsStarting(t *testing.T) {
	mock := chattest.Start(t, chattest.Options{NotReadyStreams: 2})
	client, _, service := newClient(t, mock, 5*time.Second)
	defer client.Close()
	service.StartupWait = 10 * time.Millisecond
	text, _, _, err := service.Send("hello mock", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if text != "Hello from mock" {
		t.Fatalf("reply = %q", text)
	}
	if got := mock.PromptCount(); got != 1 {
		t.Fatalf("the prompt was taken %d times, want 1", got)
	}
}

func TestSendStopsRetryingWhenTheVMNeverStarts(t *testing.T) {
	mock := chattest.Start(t, chattest.Options{NotReadyStreams: 1000})
	client, _, service := newClient(t, mock, time.Second)
	defer client.Close()
	service.StartupWait = 50 * time.Millisecond
	_, _, _, err := service.Send("never taken", "", false)
	httpErr := new(hatch.HTTPError)
	if !errors.As(err, &httpErr) || httpErr.Status != 502 {
		t.Fatalf("error = %#v", err)
	}
	if got := mock.PromptCount(); got != 0 {
		t.Fatalf("a refused prompt was counted %d times", got)
	}
}

func TestSendDoesNotRetryOtherFailures(t *testing.T) {
	mock := chattest.Start(t, chattest.Options{FailStream: true})
	client, _, service := newClient(t, mock, 2*time.Second)
	defer client.Close()
	service.StartupWait = 10 * time.Millisecond
	if _, _, _, err := service.Send("this must fail once", "", false); err == nil {
		t.Fatal("send unexpectedly succeeded")
	}
	if got := mock.PromptCount(); got != 1 {
		t.Fatalf("prompt reached the server %d times, want exactly 1", got)
	}
}

func TestSendRetriesAStartupRefusalThatArrivesLate(t *testing.T) {
	mock := chattest.Start(t, chattest.Options{NotReadyStreams: 1, NotReadyDelay: 400 * time.Millisecond})
	client, _, service := newClient(t, mock, 10*time.Second)
	defer client.Close()
	service.StartupWait = 10 * time.Millisecond
	service.QuickAckWait = 50 * time.Millisecond
	text, _, _, err := service.Send("hello mock", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if text != "Hello from mock" || mock.PromptCount() != 1 {
		t.Fatalf("reply = %q, prompts taken = %d", text, mock.PromptCount())
	}
}

func TestStartupRetryWindowIsConfigurable(t *testing.T) {
	mock := chattest.Start(t, chattest.Options{NotReadyStreams: 2})
	client, _, service := newClient(t, mock, 2*time.Second)
	defer client.Close()
	service.StartupWait = 5 * time.Millisecond
	service.StartupRetryWindow = 500 * time.Millisecond
	reply, _, _, err := service.Send("hello", "", true)
	if err != nil {
		t.Fatalf("retry within the window failed: %v", err)
	}
	if reply == "" {
		t.Fatal("empty reply")
	}
}

func TestStartupRetryGivesUpAtWindow(t *testing.T) {
	mock := chattest.Start(t, chattest.Options{NotReadyStreams: 50, NotReadyDelay: 20 * time.Millisecond})
	client, _, service := newClient(t, mock, 2*time.Second)
	defer client.Close()
	service.StartupWait = time.Millisecond
	service.StartupRetryWindow = 10 * time.Millisecond
	started := time.Now()
	if _, _, _, err := service.Send("hello", "", true); err == nil {
		t.Fatal("expected a startup_not_ready error")
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("giving up took %v; the window was not honoured", elapsed)
	}
}

func TestPollingStopsWhenRateLimited(t *testing.T) {
	mock := chattest.Start(t, chattest.Options{HistoryStatus: 429})
	client, _, service := newClient(t, mock, 3*time.Second)
	defer client.Close()
	_, _, _, err := service.Send("hello", "", false)
	httpErr := new(hatch.HTTPError)
	if !errors.As(err, &httpErr) || httpErr.Status != 429 {
		t.Fatalf("error = %v", err)
	}
	if got := mock.PromptCount(); got != 0 {
		t.Fatalf("the prompt was posted %d times after a 429", got)
	}
	if got := mock.HistoryCount(); got > 1 {
		t.Fatalf("history was requested %d times after a 429", got)
	}
}

func TestPollingStopsWhenRateLimitedAfterPrompt(t *testing.T) {
	mock := chattest.Start(t, chattest.Options{HistoryStatus: 429, HistoryStatusAfter: 1})
	client, _, service := newClient(t, mock, 3*time.Second)
	defer client.Close()
	_, _, _, err := service.Send("hello", "", false)
	httpErr := new(hatch.HTTPError)
	if !errors.As(err, &httpErr) || httpErr.Status != 429 {
		t.Fatalf("error = %v", err)
	}
	if prompts, reads := mock.PromptCount(), mock.HistoryCount(); prompts > 1 || reads != 2 {
		t.Fatalf("prompts = %d, history reads = %d", prompts, reads)
	}
}
