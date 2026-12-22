package openaiserver

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func getMetrics(t *testing.T, ts *httptest.Server, key string) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest("GET", ts.URL+"/metrics", nil)
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	body, _ := io.ReadAll(resp.Body)
	return resp, string(body)
}

func TestMetricsRequiresAuthAndCounts(t *testing.T) {
	ts := newTest(t, &fakeAsker{reply: "ok"}, 0)
	if resp, _ := getMetrics(t, ts, ""); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated metrics = %d, want 401", resp.StatusCode)
	}
	resp, err := http.Get(ts.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()

	authResp, body := getMetrics(t, ts, testKey)
	if authResp.StatusCode != http.StatusOK {
		t.Fatalf("metrics = %d", authResp.StatusCode)
	}
	for _, want := range []string{
		`musechat_http_requests_total{path="/healthz",status="200"} 1`,
		`musechat_http_request_duration_seconds_count`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("metrics missing %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "prompt") || strings.Contains(body, "Bearer") {
		t.Fatalf("metrics leaked request data:\n%s", body)
	}
}

type startAsker struct {
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (a *startAsker) Ask(ctx context.Context, _, _ string, _ func(string)) (string, string, error) {
	a.once.Do(func() { close(a.started) })
	select {
	case <-a.release:
		return "ok", "sess-1", nil
	case <-ctx.Done():
		return "", "", ctx.Err()
	}
}

func TestMetricsCountsBusyRejections(t *testing.T) {
	asker := &startAsker{started: make(chan struct{}), release: make(chan struct{})}
	h, err := NewHandler(Config{Asker: asker, APIKey: testKey, QueueWait: 30 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)

	first := make(chan *http.Response, 1)
	go func() {
		resp := postNoFatal(ts, testKey, `{"messages":[{"role":"user","content":"hi"}]}`)
		first <- resp
	}()
	select {
	case <-asker.started:
	case <-time.After(2 * time.Second):
		t.Fatal("first request never reached the backend")
	}
	second := postNoFatal(ts, testKey, `{"messages":[{"role":"user","content":"hi"}]}`)
	if second.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("second = %d, want 429", second.StatusCode)
	}
	if second.Header.Get("Retry-After") == "" {
		t.Fatal("429 is missing Retry-After")
	}
	close(asker.release)
	resp := <-first
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("first = %d", resp.StatusCode)
	}
	_ = resp.Body.Close()

	_, body := getMetrics(t, ts, testKey)
	if !strings.Contains(body, `status="429"`) {
		t.Fatalf("metrics did not count the 429:\n%s", body)
	}
}

func postNoFatal(ts *httptest.Server, key, body string) *http.Response {
	req, _ := http.NewRequest("POST", ts.URL+"/v1/chat/completions", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return &http.Response{StatusCode: 0, Body: io.NopCloser(strings.NewReader(err.Error()))}
	}
	return resp
}

func TestRequestLoggerSeesNoBodies(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	h, err := NewHandler(Config{
		Asker:  &fakeAsker{reply: "secret reply"},
		APIKey: testKey,
		LogRequests: func(method, path string, status int, elapsed time.Duration) {
			mu.Lock()
			seen = append(seen, method+" "+path+" "+http.StatusText(status))
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	resp := post(t, ts, testKey, `{"messages":[{"role":"user","content":"secret prompt"}]}`, nil)
	_, _ = io.ReadAll(resp.Body)
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 1 || seen[0] != "POST /v1/chat/completions OK" {
		t.Fatalf("log lines = %q", seen)
	}
}

func TestTenConcurrentRequestsUseTheQueue(t *testing.T) {
	asker := &slowAsker{delay: 2 * time.Millisecond}
	h, err := NewHandler(Config{Asker: asker, APIKey: testKey, QueueWait: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(h)
	defer ts.Close()
	const n = 10
	statuses := make(chan int, n)
	for i := 0; i < n; i++ {
		go func() {
			resp := postNoFatal(ts, testKey, `{"messages":[{"role":"user","content":"hi"}]}`)
			statuses <- resp.StatusCode
			_ = resp.Body.Close()
		}()
	}
	for i := 0; i < n; i++ {
		if status := <-statuses; status != http.StatusOK {
			t.Fatalf("request %d = %d, want 200", i, status)
		}
	}
	if got := asker.count.Load(); got != n {
		t.Fatalf("backend calls = %d, want %d", got, n)
	}
}

type slowAsker struct {
	delay time.Duration
	count atomic.Int32
}

func (s *slowAsker) Ask(ctx context.Context, _, _ string, _ func(string)) (string, string, error) {
	select {
	case <-time.After(s.delay):
	case <-ctx.Done():
		return "", "", ctx.Err()
	}
	s.count.Add(1)
	return "ok", "sess-1", nil
}

func TestStreamCancelReachesBackend(t *testing.T) {
	asker := newCancelAsker()
	h, err := NewHandler(Config{Asker: asker, APIKey: testKey, QueueWait: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(h)
	defer ts.Close()
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "POST", ts.URL+"/v1/responses", strings.NewReader(`{"input":"hi","stream":true}`))
	req.Header.Set("Authorization", "Bearer "+testKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-asker.started:
	case <-time.After(2 * time.Second):
		t.Fatal("backend was never called")
	}
	cancel()
	_ = resp.Body.Close()
	select {
	case <-asker.cancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("backend never saw the cancel")
	}
}

type cancelAsker struct {
	started   chan struct{}
	cancelled chan struct{}
}

func newCancelAsker() *cancelAsker {
	return &cancelAsker{started: make(chan struct{}, 1), cancelled: make(chan struct{}, 1)}
}

func (a *cancelAsker) Ask(ctx context.Context, _, _ string, _ func(string)) (string, string, error) {
	select {
	case a.started <- struct{}{}:
	default:
	}
	<-ctx.Done()
	select {
	case a.cancelled <- struct{}{}:
	default:
	}
	return "", "", ctx.Err()
}
