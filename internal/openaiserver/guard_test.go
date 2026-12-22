package openaiserver

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func guardReq(t *testing.T, cfg Config, method, host, origin string) *httptest.ResponseRecorder {
	t.Helper()
	cfg.Asker, cfg.APIKey = &fakeAsker{reply: "x"}, testKey
	h, err := NewHandler(cfg)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(method, "/v1/models", nil)
	req.Host = host
	req.Header.Set("Authorization", "Bearer "+testKey)
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestRebindingHostRejected(t *testing.T) {
	for _, host := range []string{"evil.example.com", "evil.example.com:8080", "10.0.0.5:8080", "localhost.evil.com"} {
		rec := guardReq(t, Config{}, "GET", host, "")
		if rec.Code != 403 || !strings.Contains(rec.Body.String(), `"forbidden_host"`) {
			t.Fatalf("host %q: %d %s", host, rec.Code, rec.Body)
		}
	}
	h, _ := NewHandler(Config{Asker: &fakeAsker{}, APIKey: testKey})
	req := httptest.NewRequest("GET", "/healthz", nil)
	req.Host = "evil.example.com"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 403 {
		t.Fatalf("healthz rebinding: %d", rec.Code)
	}
}

func TestLoopbackHostAccepted(t *testing.T) {
	for _, host := range []string{"127.0.0.1:8080", "127.0.0.1", "localhost:11434", "LOCALHOST", "[::1]:8080", "[::1]", "::1"} {
		if rec := guardReq(t, Config{}, "GET", host, ""); rec.Code != 200 {
			t.Fatalf("host %q: %d", host, rec.Code)
		}
	}
}

func TestOriginChecks(t *testing.T) {
	for _, origin := range []string{"https://evil.example.com", "null", "http://localhost.evil.com"} {
		rec := guardReq(t, Config{}, "GET", "127.0.0.1:8080", origin)
		if rec.Code != 403 || !strings.Contains(rec.Body.String(), `"forbidden_origin"`) {
			t.Fatalf("origin %q: %d %s", origin, rec.Code, rec.Body)
		}
	}
	if rec := guardReq(t, Config{}, "GET", "127.0.0.1:8080", "http://localhost:3000"); rec.Code != 200 {
		t.Fatalf("loopback origin: %d", rec.Code)
	}
	if rec := guardReq(t, Config{}, "GET", "127.0.0.1:8080", ""); rec.Code != 200 {
		t.Fatalf("no origin: %d", rec.Code)
	}
}

func TestInsecureRelaxesOnlyHost(t *testing.T) {
	cfg := Config{AllowAnyHost: true}
	if rec := guardReq(t, cfg, "GET", "192.168.1.5:8080", ""); rec.Code != 200 {
		t.Fatalf("host not relaxed: %d", rec.Code)
	}
	if rec := guardReq(t, cfg, "GET", "192.168.1.5:8080", "https://evil.example.com"); rec.Code != 403 {
		t.Fatalf("origin relaxed: %d", rec.Code)
	}
}

func TestPreflightNotPermissive(t *testing.T) {
	rec := guardReq(t, Config{}, "OPTIONS", "127.0.0.1:8080", "")
	if rec.Header().Get("Access-Control-Allow-Origin") != "" || rec.Header().Get("Access-Control-Allow-Methods") != "" {
		t.Fatalf("CORS headers: %v", rec.Header())
	}
	rec = guardReq(t, Config{}, "OPTIONS", "127.0.0.1:8080", "https://evil.example.com")
	if rec.Code != 403 || rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("preflight: %d %v", rec.Code, rec.Header())
	}
}

// failWriter fails every Write after limit bytes.
type failWriter struct {
	header  http.Header
	limit   int
	written int
}

func (f *failWriter) Header() http.Header { return f.header }
func (f *failWriter) WriteHeader(int)     {}
func (f *failWriter) Write(p []byte) (int, error) {
	if f.written+len(p) > f.limit {
		return 0, errors.New("broken pipe")
	}
	f.written += len(p)
	return len(p), nil
}

type ctxAsker struct {
	cancelled chan struct{}
	sent      int
}

func (a *ctxAsker) Ask(ctx context.Context, _, _ string, onDelta func(string)) (string, string, error) {
	for i := 0; i < 5; i++ {
		onDelta("chunk")
		a.sent++
	}
	<-ctx.Done()
	close(a.cancelled)
	return "", "", ctx.Err()
}

func TestStreamWriteFailureCancelsBackend(t *testing.T) {
	asker := &ctxAsker{cancelled: make(chan struct{})}
	s := &server{cfg: Config{Asker: asker}, slot: make(chan struct{}, 1)}
	w := &failWriter{header: http.Header{}, limit: 20}
	done := make(chan struct{})
	go func() {
		s.stream(w, context.Background(), "hi", "", "muse", false)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("stream did not return after write failure")
	}
	select {
	case <-asker.cancelled:
	default:
		t.Fatal("backend context not cancelled")
	}
	if w.written > 20 {
		t.Fatalf("wrote %d bytes past failure", w.written)
	}
}

func TestStreamFailureReleasesSlot(t *testing.T) {
	asker := &ctxAsker{cancelled: make(chan struct{})}
	h, _ := NewHandler(Config{Asker: asker, APIKey: testKey, QueueWait: time.Second})
	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"stream":true,"messages":[{"role":"user","content":"hi"}]}`))
	req.Host = "127.0.0.1:1"
	req.Header.Set("Authorization", "Bearer "+testKey)
	w := &failWriter{header: http.Header{}, limit: 10}
	done := make(chan struct{})
	go func() { h.ServeHTTP(w, req); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("handler did not return")
	}
}
