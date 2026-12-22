package mcpserver

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func httpServer(t *testing.T, backend Backend) *httptest.Server {
	t.Helper()
	s := &Server{Backend: backend, Version: "test"}
	h, err := s.HTTPHandler("secret")
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return ts
}

func mcpPost(t *testing.T, ts *httptest.Server, key, accept, body string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest("POST", ts.URL+"/mcp", strings.NewReader(body))
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

func readHTTP(t *testing.T, resp *http.Response) string {
	t.Helper()
	var b strings.Builder
	buf := make([]byte, 4096)
	for {
		n, err := resp.Body.Read(buf)
		b.Write(buf[:n])
		if err != nil {
			break
		}
	}
	return b.String()
}

func TestHTTPHandlerRequiresKey(t *testing.T) {
	s := &Server{Backend: &fakeBackend{}}
	if _, err := s.HTTPHandler(""); err == nil {
		t.Fatal("empty key should fail")
	}
}

func TestHTTPHealthAndAuth(t *testing.T) {
	ts := httpServer(t, &fakeBackend{})
	resp, err := http.Get(ts.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("health = %d", resp.StatusCode)
	}
	_ = resp.Body.Close()
	for _, key := range []string{"", "wrong"} {
		resp := mcpPost(t, ts, key, "", `{"jsonrpc":"2.0","id":1,"method":"ping"}`)
		if resp.StatusCode != http.StatusUnauthorized || resp.Header.Get("WWW-Authenticate") == "" {
			t.Fatalf("key %q = %d", key, resp.StatusCode)
		}
	}
}

func TestHTTPInitializeAndTools(t *testing.T) {
	ts := httpServer(t, &fakeBackend{})
	resp := mcpPost(t, ts, "secret", "", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("initialize = %d", resp.StatusCode)
	}
	body := readHTTP(t, resp)
	if !strings.Contains(body, `"serverInfo"`) || !strings.Contains(body, `"protocolVersion":"2025-03-26"`) {
		t.Fatalf("initialize body = %s", body)
	}

	resp = mcpPost(t, ts, "secret", "", `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	body = readHTTP(t, resp)
	for _, tool := range []string{"muse_ask", "muse_chats", "muse_history", "muse_search", "muse_export", "readOnlyHint"} {
		if !strings.Contains(body, tool) {
			t.Errorf("tools/list missing %q", tool)
		}
	}
}

func TestHTTPToolsCallJSON(t *testing.T) {
	backend := &fakeBackend{}
	ts := httpServer(t, backend)
	body := `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"muse_ask","arguments":{"prompt":"hello"}}}`
	resp := mcpPost(t, ts, "secret", "application/json", body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("call = %d", resp.StatusCode)
	}
	out := readHTTP(t, resp)
	if !strings.Contains(out, `"answer"`) || !strings.Contains(out, `"session_id":"session-new"`) {
		t.Fatalf("call body = %s", out)
	}
	if backend.gotPrompt != "hello" {
		t.Fatalf("prompt = %q", backend.gotPrompt)
	}
}

func TestHTTPToolsCallSSEProgress(t *testing.T) {
	ts := httpServer(t, &fakeBackend{})
	body := `{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"_meta":{"progressToken":"p1"},"name":"muse_chats","arguments":{}}}`
	resp := mcpPost(t, ts, "secret", "text/event-stream", body)
	if resp.StatusCode != http.StatusOK || !strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("stream = %d %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	out := readHTTP(t, resp)
	if strings.Count(out, "notifications/progress") != 2 {
		t.Fatalf("progress events missing:\n%s", out)
	}
	if !strings.Contains(out, `"progressToken":"p1"`) || !strings.Contains(out, "event: message") {
		t.Fatalf("stream body:\n%s", out)
	}
	if !strings.Contains(out, `"id":8`) {
		t.Fatalf("final response missing:\n%s", out)
	}
}

func TestHTTPRejectsOtherHostsAndBadRequests(t *testing.T) {
	ts := httpServer(t, &fakeBackend{})
	req, _ := http.NewRequest("POST", ts.URL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	req.Host = "evil.example"
	req.Header.Set("Authorization", "Bearer secret")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("evil host = %d", resp.StatusCode)
	}
	_ = resp.Body.Close()

	resp = mcpPost(t, ts, "secret", "", `not json`)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad json = %d", resp.StatusCode)
	}
	resp = mcpPost(t, ts, "secret", "", `{"jsonrpc":"2.0","id":3,"method":"unknown"}`)
	if out := readHTTP(t, resp); !strings.Contains(out, "-32601") {
		t.Fatalf("unknown method = %s", out)
	}
}

func TestHTTPGetMCPReturnsMethodNotAllowed(t *testing.T) {
	ts := httpServer(t, &fakeBackend{})
	resp, err := http.Get(ts.URL + "/mcp")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("GET /mcp = %d, want 405", resp.StatusCode)
	}
	if allow := resp.Header.Get("Allow"); allow != "POST" {
		t.Fatalf("Allow = %q, want POST", allow)
	}
	health, err := http.Get(ts.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	_ = health.Body.Close()
	if health.StatusCode != http.StatusOK {
		t.Fatalf("healthz = %d", health.StatusCode)
	}
}

func TestHTTPChecksOriginHeader(t *testing.T) {
	ts := httpServer(t, &fakeBackend{})
	post := func(origin string) int {
		req, _ := http.NewRequest("POST", ts.URL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
		req.Header.Set("Authorization", "Bearer secret")
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	for _, origin := range []string{"https://evil.example", "null", "http://192.168.1.5:8080"} {
		if status := post(origin); status != http.StatusForbidden {
			t.Fatalf("origin %q = %d, want 403", origin, status)
		}
	}
	for _, origin := range []string{"http://127.0.0.1:11436", "http://localhost:3000", "http://[::1]:11436"} {
		if status := post(origin); status != http.StatusOK {
			t.Fatalf("loopback origin %q = %d, want 200", origin, status)
		}
	}

	allowServer := &Server{Backend: &fakeBackend{}, AllowAnyHost: true}
	handler, err := allowServer.HTTPHandler("secret")
	if err != nil {
		t.Fatal(err)
	}
	allowTS := httptest.NewServer(handler)
	defer allowTS.Close()
	req, _ := http.NewRequest("POST", allowTS.URL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	req.Header.Set("Authorization", "Bearer secret")
	req.Header.Set("Origin", "https://evil.example")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("AllowAnyHost cross-site origin = %d, want 403", resp.StatusCode)
	}
	req, _ = http.NewRequest("POST", allowTS.URL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	req.Header.Set("Authorization", "Bearer secret")
	req.Host = "muse.lan:11436"
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("AllowAnyHost host = %d, want 200", resp.StatusCode)
	}
}

func TestHTTPBatchArrayIsInvalidRequest(t *testing.T) {
	ts := httpServer(t, &fakeBackend{})
	resp := mcpPost(t, ts, "secret", "", `[{"jsonrpc":"2.0","id":1,"method":"ping"}]`)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("batch status = %d, want 400", resp.StatusCode)
	}
	out := readHTTP(t, resp)
	if !strings.Contains(out, "-32600") || strings.Contains(out, "-32700") {
		t.Fatalf("batch response = %s, want -32600 Invalid Request", out)
	}
}

func TestHTTPPreservesLargeIntegerID(t *testing.T) {
	ts := httpServer(t, &fakeBackend{})
	resp := mcpPost(t, ts, "secret", "", `{"jsonrpc":"2.0","id":9007199254740993,"method":"ping"}`)
	out := readHTTP(t, resp)
	if !strings.Contains(out, `"id":9007199254740993`) {
		t.Fatalf("large id was not echoed exactly: %s", out)
	}
}

func TestHTTPDeleteMCPReturnsMethodNotAllowed(t *testing.T) {
	ts := httpServer(t, &fakeBackend{})
	for _, method := range []string{http.MethodGet, http.MethodDelete} {
		req, _ := http.NewRequest(method, ts.URL+"/mcp", nil)
		req.Header.Set("Authorization", "Bearer secret")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusMethodNotAllowed || resp.Header.Get("Allow") != http.MethodPost {
			t.Fatalf("%s /mcp = %d, Allow %q", method, resp.StatusCode, resp.Header.Get("Allow"))
		}
	}
}

func TestHTTPRejectsUnsupportedProtocolHeader(t *testing.T) {
	ts := httpServer(t, &fakeBackend{})
	for _, tc := range []struct {
		header string
		want   int
	}{
		{"", http.StatusOK},
		{"2025-06-18", http.StatusOK},
		{"2024-11-05", http.StatusOK},
		{"1999-01-01", http.StatusBadRequest},
	} {
		req, _ := http.NewRequest("POST", ts.URL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
		req.Header.Set("Authorization", "Bearer secret")
		if tc.header != "" {
			req.Header.Set("MCP-Protocol-Version", tc.header)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != tc.want {
			t.Errorf("header %q: status %d, want %d", tc.header, resp.StatusCode, tc.want)
		}
	}
}
