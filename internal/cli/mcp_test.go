package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Furtsy/musechat/internal/chat/chattest"

	"github.com/Furtsy/musechat/internal/chat"
	"github.com/Furtsy/musechat/internal/hatch"
	"github.com/Furtsy/musechat/internal/mcpserver"
	"github.com/Furtsy/musechat/internal/state"
)

type fakeSender struct {
	st      *state.State
	active  atomic.Int32
	overlap atomic.Bool
}

func (f *fakeSender) SendStream(_ context.Context, _, _ string, _ bool, _ func(string)) (string, string, string, error) {
	if f.active.Add(1) > 1 {
		f.overlap.Store(true)
	}
	f.st.CurrentSession = "side-chat"
	f.st.Sessions = append(f.st.Sessions, state.Session{SessionID: "side-chat"})
	for i := 0; i < 1000; i++ {
		_ = f.st.CurrentSession
	}
	f.active.Add(-1)
	return "ok", "", "side-chat", nil
}

func TestMCPBackendAskSerialized(t *testing.T) {
	st := &state.State{CurrentSession: "original"}
	fake := &fakeSender{st: st}
	b := &mcpBackend{sender: fake, st: st}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, _ = b.Ask(context.Background(), "hi", "")
		}()
	}
	wg.Wait()
	if fake.overlap.Load() {
		t.Fatal("asks overlapped")
	}
	if st.CurrentSession != "original" {
		t.Fatalf("CurrentSession = %q", st.CurrentSession)
	}
	if len(st.Sessions) != 0 {
		t.Fatalf("side chats leaked into the saved chat list: %+v", st.Sessions)
	}
}

// The connection opens on the first tool call and a failed dial is reported to
// that call, then retried, instead of ending the server.
func TestMCPBackendDialsLazilyAndRetries(t *testing.T) {
	dials := 0
	boom := errors.New("not signed in")
	b := &mcpBackend{st: &state.State{}, dial: func() (*hatch.Client, *chat.Service, error) {
		dials++
		return nil, nil, boom
	}}
	if dials != 0 {
		t.Fatal("dialled before any tool call")
	}
	for i := 1; i <= 2; i++ {
		if _, _, err := b.Ask(context.Background(), "hi", ""); !errors.Is(err, boom) {
			t.Fatalf("Ask err = %v", err)
		}
		if dials != i {
			t.Fatalf("after %d asks, dials = %d", i, dials)
		}
	}
	if _, err := b.Chats(context.Background(), 5); !errors.Is(err, boom) {
		t.Fatalf("Chats err = %v", err)
	}
	b.close() // never connected: must not panic
}

func TestMCPHTTPRejectsNonLoopback(t *testing.T) {
	f := flags{values: map[string]string{}, bools: map[string]bool{}}
	err := serveMCPHTTP(context.Background(), nil, f, "0.0.0.0:11436")
	if code, _ := classify(err); code != exitUsage {
		t.Fatalf("err = %v (code %d)", err, code)
	}
	if err := serveMCPHTTP(context.Background(), nil, f, "not-an-address"); err == nil {
		t.Fatal("a malformed --http address must fail")
	}
}

type blockingSender struct {
	entered chan struct{}
	release chan struct{}
}

func (s *blockingSender) SendStream(ctx context.Context, _, _ string, _ bool, _ func(string)) (string, string, string, error) {
	select {
	case s.entered <- struct{}{}:
	default:
	}
	select {
	case <-s.release:
		return "ok", "", "side-chat", nil
	case <-ctx.Done():
		return "", "", "", ctx.Err()
	}
}

func TestMCPBackendCancellationWhileBlocked(t *testing.T) {
	sender := &blockingSender{entered: make(chan struct{}, 1), release: make(chan struct{})}
	b := &mcpBackend{sender: sender, st: &state.State{CurrentSession: "keep"}}

	firstDone := make(chan error, 1)
	go func() {
		_, _, err := b.Ask(context.Background(), "first", "")
		firstDone <- err
	}()
	select {
	case <-sender.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("first ask never reached the sender")
	}

	ctx, cancel := context.WithCancel(context.Background())
	secondDone := make(chan error, 1)
	go func() {
		_, _, err := b.Ask(ctx, "second", "")
		secondDone <- err
	}()
	select {
	case err := <-secondDone:
		t.Fatalf("second ask finished before cancel: %v", err)
	case <-time.After(30 * time.Millisecond):
	}
	cancel()
	select {
	case err := <-secondDone:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("waiting ask err = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("waiting ask ignored cancellation")
	}

	// Chats, History and Export must also respect cancellation while queued
	// behind the active call instead of hanging on the semaphore.
	for _, tc := range []struct {
		name string
		call func(context.Context) error
	}{
		{"chats", func(ctx context.Context) error { _, err := b.Chats(ctx, 5); return err }},
		{"history", func(ctx context.Context) error { _, err := b.History(ctx, "s", 5); return err }},
		{"export", func(ctx context.Context) error {
			_, err := b.Export(ctx, mcpserver.ExportOptions{Dir: "out"})
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan error, 1)
			go func() { done <- tc.call(ctx) }()
			select {
			case err := <-done:
				t.Fatalf("%s finished before cancel: %v", tc.name, err)
			case <-time.After(30 * time.Millisecond):
			}
			cancel()
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("%s err = %v, want context.Canceled", tc.name, err)
				}
			case <-time.After(2 * time.Second):
				t.Fatalf("%s ignored cancellation while queued", tc.name)
			}
		})
	}

	close(sender.release)
	select {
	case err := <-firstDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("first ask did not finish")
	}
}

func TestMCPBackendCloseDoesNotDeadlock(t *testing.T) {
	sender := &blockingSender{entered: make(chan struct{}, 1), release: make(chan struct{})}
	b := &mcpBackend{sender: sender, st: &state.State{CurrentSession: "keep"}}

	firstDone := make(chan error, 1)
	go func() {
		_, _, err := b.Ask(context.Background(), "first", "")
		firstDone <- err
	}()
	select {
	case <-sender.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("ask never reached the sender")
	}

	// A queued waiter canceled by its context must not block Close.
	ctx, cancel := context.WithCancel(context.Background())
	waitDone := make(chan error, 1)
	go func() {
		_, _, err := b.Ask(ctx, "queued", "")
		waitDone <- err
	}()
	time.Sleep(20 * time.Millisecond)
	cancel()
	select {
	case err := <-waitDone:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("queued ask err = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("queued ask did not cancel")
	}

	closeDone := make(chan struct{})
	go func() {
		b.close()
		close(closeDone)
	}()
	select {
	case <-closeDone:
		t.Fatal("close returned while an ask was in flight")
	case <-time.After(30 * time.Millisecond):
	}
	close(sender.release)
	select {
	case err := <-firstDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("first ask did not finish")
	}
	select {
	case <-closeDone:
	case <-time.After(2 * time.Second):
		t.Fatal("close did not finish")
	}
	b.close() // idempotent close must not deadlock
}

func TestMCPBackendHistorySkipsBlankMessagesAndRestoresSession(t *testing.T) {
	st, service := newMockService(t, chattest.Options{
		Sessions: mockSessions(),
		StaticHistory: []any{
			map[string]any{"message_id": "u1", "event_name": "message.user", "display_text": "question"},
			map[string]any{"message_id": "blank", "event_name": "message.assistant", "display_text": "   "},
			map[string]any{"message_id": "a1", "event_name": "message.assistant", "display_text": "answer"},
		},
	})
	st.CurrentSession = "keep"
	st.Sessions = []state.Session{{SessionID: "keep"}}
	b := &mcpBackend{service: service, sender: service, st: st}

	messages, err := b.History(context.Background(), "s-old", 30)
	if err != nil {
		t.Fatal(err)
	}

	if len(messages) != 2 || messages[0].Text != "question" || messages[1].Text != "answer" {
		t.Fatalf("messages = %#v", messages)
	}
	if st.CurrentSession != "keep" {
		t.Fatalf("current session = %q, want keep", st.CurrentSession)
	}
}

func TestMCPBackendExportAndSearchStayInsideWorkingDirectory(t *testing.T) {
	st, service := newMockService(t, chattest.Options{
		Sessions: mockSessions(),
		StaticHistory: []any{
			map[string]any{"message_id": "u1", "event_name": "message.user", "display_text": "question"},
			map[string]any{"message_id": "a1", "event_name": "message.assistant", "display_text": "answer"},
		},
	})
	st.CurrentSession = "keep"
	b := &mcpBackend{service: service, sender: service, st: st}
	t.Chdir(t.TempDir())

	files, err := b.Export(context.Background(), mcpserver.ExportOptions{Dir: "exports", Format: "md"})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 {
		t.Fatalf("exported files = %#v", files)
	}
	for _, file := range files {
		if file.Messages != 2 {
			t.Fatalf("exported file = %#v, want 2 messages", file)
		}
		if _, err := os.Stat(file.Path); err != nil {
			t.Fatalf("exported file %q missing: %v", file.Path, err)
		}
	}
	if st.CurrentSession != "keep" {
		t.Fatalf("current session = %q, want keep", st.CurrentSession)
	}

	hits, err := b.Search(context.Background(), "question", "exports", 0)
	if err != nil || len(hits) == 0 {
		t.Fatalf("hits = %#v, err = %v", hits, err)
	}
	if len(hits[0].Matches) == 0 || strings.TrimSpace(hits[0].File) == "" {
		t.Fatalf("hit lacks file or matches: %#v", hits[0])
	}

	limited, err := b.Search(context.Background(), "question", "exports", 1)
	if err != nil || len(limited) != 1 {
		t.Fatalf("limited hits = %#v, err = %v", limited, err)
	}
	if _, err := b.Search(context.Background(), "question", "..", 0); err == nil {
		t.Fatal("search outside working directory should fail")
	}

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := b.History(canceled, "s-old", 30); !errors.Is(err, context.Canceled) {
		t.Fatalf("History canceled error = %v", err)
	}
	if _, err := b.Export(canceled, mcpserver.ExportOptions{Dir: "exports"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("Export canceled error = %v", err)
	}
	if _, err := b.Search(canceled, "question", "exports", 0); !errors.Is(err, context.Canceled) {
		t.Fatalf("Search canceled error = %v", err)
	}
}

func TestMCPBackendSearchSkipsSecretsAndRedactsSnippets(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.MkdirAll(filepath.Join("exports", ".ssh"), 0o700); err != nil {
		t.Fatal(err)
	}
	const token = "ghp_" + "abcdefghijklmnopqrstuvwxyz0123456789"
	files := map[string]string{
		"exports/secrets.json": `{"api_key":"needle ` + token + `"}`,
		"exports/.env":         "needle " + token + "\n",
		"exports/.ssh/config":  "needle " + token + "\n",
		"exports/notes.md":     "needle token = " + token + "\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.FromSlash(name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	b := &mcpBackend{}
	hits, err := b.Search(context.Background(), "needle", "exports", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || filepath.Base(hits[0].File) != "notes.md" {
		t.Fatalf("hits = %#v, want only notes.md", hits)
	}
	if len(hits[0].Matches) == 0 {
		t.Fatal("notes.md hit has no matches")
	}
	for _, match := range hits[0].Matches {
		if strings.Contains(match.Text, token) || strings.Contains(match.Text, "ghp_") {
			t.Fatalf("snippet leaked the token: %q", match.Text)
		}
		if !strings.Contains(match.Text, "needle") || !strings.Contains(match.Text, "[REDACTED]") {
			t.Fatalf("snippet not redacted as expected: %q", match.Text)
		}
	}
	if hits, err := b.Search(context.Background(), token, "exports", 0); err != nil || len(hits) != 0 {
		t.Fatalf("searching for the token itself = %#v, err = %v; want no hits", hits, err)
	}
}

func TestMCPBackendSearchCapsQueryAndHonorsContext(t *testing.T) {
	t.Chdir(t.TempDir())
	b := &mcpBackend{}
	if _, err := b.Search(context.Background(), strings.Repeat("a", maxSearchQueryBytes+1), "", 0); err == nil {
		t.Fatal("oversized search query accepted")
	}
	tooMany := strings.TrimSpace(strings.Repeat("term ", maxSearchTerms+1))
	if _, err := b.Search(context.Background(), tooMany, "", 0); err == nil {
		t.Fatal("search query with too many terms accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := b.Search(ctx, "question", "", 0); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Search error = %v, want context.Canceled", err)
	}
}

func TestMCPCommandRejectsNonLoopbackHTTPBeforeConnecting(t *testing.T) {
	for _, addr := range []string{"0.0.0.0:11436", "not-an-address"} {
		err := mcpCommand(
			&state.State{Cookies: map[string]string{}},
			flags{values: map[string]string{"http": addr}, bools: map[string]bool{}},
			func(string, string) {},
		)
		if err == nil || !strings.Contains(err.Error(), "--http") {
			t.Fatalf("mcpCommand(%q) error = %v, want --http usage error", addr, err)
		}
	}
}

func TestServeMCPHTTPServesUntilContextCanceled(t *testing.T) {
	t.Setenv("MUSE_API_KEY", "")
	backend := &mcpBackend{
		st:     &state.State{Cookies: map[string]string{}},
		sender: &agentFakeSender{},
	}
	server := &mcpserver.Server{Backend: backend, Version: "test"}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	var err error
	captureStderr(t, func() {
		err = serveMCPHTTP(
			ctx,
			server,
			flags{values: map[string]string{}, bools: map[string]bool{}},
			"127.0.0.1:0",
		)
	})
	if err != nil {
		t.Fatalf("serveMCPHTTP error = %v", err)
	}
}
