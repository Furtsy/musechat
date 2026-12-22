package mcpserver

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
)

type fakeBackend struct {
	mu                    sync.Mutex
	ask                   func(context.Context, string, string) (string, string, error)
	chats                 func(context.Context, int) ([]Chat, error)
	history               func(context.Context, string, int) ([]Message, error)
	search                func(context.Context, string, string, int) ([]SearchHit, error)
	export                func(context.Context, ExportOptions) ([]ExportedFile, error)
	gotPrompt, gotSession string
	gotLimit              int
	gotHistorySession     string
	gotHistoryLimit       int
	gotSearchQuery        string
	gotSearchDir          string
	gotSearchLimit        int
	gotExport             ExportOptions
}

func (f *fakeBackend) Ask(ctx context.Context, prompt, session string) (string, string, error) {
	f.mu.Lock()
	f.gotPrompt, f.gotSession = prompt, session
	f.mu.Unlock()
	if f.ask != nil {
		return f.ask(ctx, prompt, session)
	}
	return "answer", "session-new", nil
}
func (f *fakeBackend) Chats(ctx context.Context, limit int) ([]Chat, error) {
	f.mu.Lock()
	f.gotLimit = limit
	f.mu.Unlock()
	if f.chats != nil {
		return f.chats(ctx, limit)
	}
	return []Chat{{ID: "c1", Title: "First", UpdatedAt: "today"}}, nil
}
func (f *fakeBackend) History(ctx context.Context, session string, limit int) ([]Message, error) {
	f.mu.Lock()
	f.gotHistorySession, f.gotHistoryLimit = session, limit
	f.mu.Unlock()
	if f.history != nil {
		return f.history(ctx, session, limit)
	}
	return []Message{{ID: "m1", Role: "user", Text: "what is muse"}}, nil
}
func (f *fakeBackend) Search(ctx context.Context, query, dir string, limit int) ([]SearchHit, error) {
	f.mu.Lock()
	f.gotSearchQuery, f.gotSearchDir, f.gotSearchLimit = query, dir, limit
	f.mu.Unlock()
	if f.search != nil {
		return f.search(ctx, query, dir, limit)
	}
	return []SearchHit{{File: "j1.md", Score: 2, Matches: []MatchLine{{Line: 4, Text: "muse hit"}}}}, nil
}
func (f *fakeBackend) Export(ctx context.Context, opts ExportOptions) ([]ExportedFile, error) {
	f.mu.Lock()
	f.gotExport = opts
	f.mu.Unlock()
	if f.export != nil {
		return f.export(ctx, opts)
	}
	return []ExportedFile{{SessionID: "c1", Title: "First", Path: "muse-export/first.md", Messages: 3}}, nil
}

func run(t *testing.T, backend Backend, input string) []map[string]any {
	t.Helper()
	inReader, inWriter := io.Pipe()
	outReader, outWriter := io.Pipe()
	go func() {
		_, _ = io.WriteString(inWriter, input)
		_ = inWriter.Close()
	}()
	serveErr := make(chan error, 1)
	go func() {
		serveErr <- (&Server{Backend: backend}).Serve(context.Background(), inReader, outWriter)
		_ = outWriter.Close()
	}()
	data, readErr := io.ReadAll(outReader)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if err := <-serveErr; err != nil {
		t.Fatal(err)
	}
	var results []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var value map[string]any
		if err := json.Unmarshal([]byte(line), &value); err != nil {
			t.Fatalf("invalid output %q: %v", line, err)
		}
		results = append(results, value)
	}
	return results
}

func TestHandshakeAndListing(t *testing.T) {
	input := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05"}}` + "\n"
	input += `{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n"
	input += `{"jsonrpc":"2.0","id":2,"method":"ping"}` + "\n"
	input += `{"jsonrpc":"2.0","id":3,"method":"tools/list"}` + "\n"
	got := run(t, &fakeBackend{}, input)
	if len(got) != 3 {
		t.Fatalf("got %d responses", len(got))
	}
	result := got[0]["result"].(map[string]any)
	if result["protocolVersion"] != "2024-11-05" {
		t.Fatalf("version: %#v", result)
	}
	if _, ok := result["capabilities"].(map[string]any)["tools"]; !ok {
		t.Fatalf("capabilities: %#v", result)
	}
	if got[1]["result"].(map[string]any) == nil {
		t.Fatal("ping result missing")
	}
	tools := got[2]["result"].(map[string]any)["tools"].([]any)
	if len(tools) != 5 {
		t.Fatalf("tools: %#v", tools)
	}
	for i, name := range []string{"muse_ask", "muse_chats", "muse_history", "muse_search", "muse_export"} {
		if tools[i].(map[string]any)["name"] != name {
			t.Fatalf("tool %d: %#v", i, tools[i])
		}
	}
	ask := tools[0].(map[string]any)
	if ask["name"] != "muse_ask" || ask["inputSchema"].(map[string]any)["required"].([]any)[0] != "prompt" {
		t.Fatalf("ask schema: %#v", ask)
	}
	chats := tools[1].(map[string]any)
	limit := chats["inputSchema"].(map[string]any)["properties"].(map[string]any)["limit"].(map[string]any)
	if limit["minimum"] != float64(1) || limit["maximum"] != float64(50) {
		t.Fatalf("limit schema: %#v", limit)
	}
}

func TestInitializeNegotiatesUnknownVersionToLatest(t *testing.T) {
	for _, tc := range []struct{ asked, want string }{
		{"2025-03-26", "2025-03-26"},
		{"2025-06-18", "2025-06-18"},
		{"2099-01-01", ProtocolVersion},
		{"", ProtocolVersion},
	} {
		raw, _ := json.Marshal(map[string]string{"protocolVersion": tc.asked})
		if got := initializeResult(raw, "test")["protocolVersion"]; got != tc.want {
			t.Errorf("asked %q: got %v, want %q", tc.asked, got, tc.want)
		}
	}
}

func TestToolCalls(t *testing.T) {
	t.Run("ask", func(t *testing.T) {
		backend := &fakeBackend{}
		got := run(t, backend, `{"jsonrpc":"2.0","id":"a","method":"tools/call","params":{"name":"muse_ask","arguments":{"prompt":"hello","session_id":"old"}}}`+"\n")
		if backend.gotPrompt != "hello" || backend.gotSession != "old" {
			t.Fatalf("backend args: %#v", backend)
		}
		result := got[0]["result"].(map[string]any)
		content := result["content"].([]any)[0].(map[string]any)
		structured := result["structuredContent"].(map[string]any)
		if content["text"] != "answer" || structured["session_id"] != "session-new" {
			t.Fatalf("result: %#v", result)
		}
		// Clients such as Claude Code show structuredContent instead of the
		// text block, so the reply has to be in it too.
		if structured["text"] != "answer" {
			t.Fatalf("structuredContent lacks the reply: %#v", structured)
		}
	})
	t.Run("chats default", func(t *testing.T) {
		backend := &fakeBackend{}
		got := run(t, backend, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"muse_chats","arguments":{}}}`+"\n")
		if backend.gotLimit != 20 {
			t.Fatalf("limit %d", backend.gotLimit)
		}
		if !strings.Contains(got[0]["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string), "c1") {
			t.Fatalf("result %#v", got)
		}
	})
	t.Run("chats without arguments", func(t *testing.T) {
		for _, call := range []string{
			`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"muse_chats"}}`,
			`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"muse_chats","arguments":null}}`,
		} {
			backend := &fakeBackend{}
			got := run(t, backend, call+"\n")
			if backend.gotLimit != 20 {
				t.Fatalf("limit %d for %s: %#v", backend.gotLimit, call, got)
			}
		}
	})
	t.Run("chats custom", func(t *testing.T) {
		backend := &fakeBackend{}
		_ = run(t, backend, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"muse_chats","arguments":{"limit":7}}}`+"\n")
		if backend.gotLimit != 7 {
			t.Fatalf("limit %d", backend.gotLimit)
		}
	})
	t.Run("history defaults", func(t *testing.T) {
		backend := &fakeBackend{}
		got := run(t, backend, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"muse_history","arguments":{"session_id":"s1"}}}`+"\n")
		if backend.gotHistorySession != "s1" || backend.gotHistoryLimit != defaultHistoryLimit {
			t.Fatalf("history args: %#v", backend)
		}
		result := got[0]["result"].(map[string]any)
		structured := result["structuredContent"].(map[string]any)
		if structured["count"] != float64(1) {
			t.Fatalf("structured: %#v", structured)
		}
		if !strings.Contains(result["content"].([]any)[0].(map[string]any)["text"].(string), "what is muse") {
			t.Fatalf("content: %#v", result)
		}
	})
	t.Run("history custom limit", func(t *testing.T) {
		backend := &fakeBackend{}
		_ = run(t, backend, `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"muse_history","arguments":{"limit":5}}}`+"\n")
		if backend.gotHistoryLimit != 5 {
			t.Fatalf("limit %d", backend.gotHistoryLimit)
		}
	})
	t.Run("search defaults", func(t *testing.T) {
		backend := &fakeBackend{}
		got := run(t, backend, `{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"muse_search","arguments":{"query":"muse"}}}`+"\n")
		if backend.gotSearchQuery != "muse" || backend.gotSearchDir != "" || backend.gotSearchLimit != defaultSearchLimit {
			t.Fatalf("search args: %#v", backend)
		}
		result := got[0]["result"].(map[string]any)
		if !strings.Contains(result["content"].([]any)[0].(map[string]any)["text"].(string), "j1.md") {
			t.Fatalf("content: %#v", result)
		}
	})
	t.Run("export defaults", func(t *testing.T) {
		backend := &fakeBackend{}
		got := run(t, backend, `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"muse_export","arguments":{}}}`+"\n")
		if backend.gotExport.Format != "md" || backend.gotExport.Dir != "" || backend.gotExport.Session != "" {
			t.Fatalf("export args: %#v", backend.gotExport)
		}
		result := got[0]["result"].(map[string]any)
		if !strings.Contains(result["content"].([]any)[0].(map[string]any)["text"].(string), "first.md") {
			t.Fatalf("content: %#v", result)
		}
	})
	t.Run("export options", func(t *testing.T) {
		backend := &fakeBackend{}
		_ = run(t, backend, `{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"muse_export","arguments":{"dir":"out","format":"json","session_id":"s9"}}}`+"\n")
		want := ExportOptions{Dir: "out", Format: "json", Session: "s9"}
		if backend.gotExport != want {
			t.Fatalf("export args: %#v", backend.gotExport)
		}
		_ = run(t, backend, `{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"muse_export","arguments":{"format":"html"}}}`+"\n")
		if backend.gotExport.Format != "html" {
			t.Fatalf("html export args: %#v", backend.gotExport)
		}
	})
}

func TestErrors(t *testing.T) {
	tests := []struct {
		name, input string
		code        float64
		toolError   bool
	}{
		{"unknown method", `{"jsonrpc":"2.0","id":1,"method":"unknown"}`, -32601, false},
		{"bad ask arguments", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"muse_ask","arguments":{}}}`, 0, true},
		{"bad chat limit", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"muse_chats","arguments":{"limit":51}}}`, 0, true},
		{"bad history limit", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"muse_history","arguments":{"limit":201}}}`, 0, true},
		{"missing search query", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"muse_search","arguments":{}}}`, 0, true},
		{"bad search limit", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"muse_search","arguments":{"query":"x","limit":201}}}`, 0, true},
		{"bad export format", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"muse_export","arguments":{"format":"pdf"}}}`, 0, true},
		{"unknown tool", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"other","arguments":{}}}`, 0, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := run(t, &fakeBackend{}, tc.input+"\n")
			if tc.code != 0 {
				if got[0]["error"].(map[string]any)["code"] != tc.code {
					t.Fatalf("response %#v", got[0])
				}
				return
			}
			if got[0]["result"].(map[string]any)["isError"] != true {
				t.Fatalf("response %#v", got[0])
			}
		})
	}
}

func TestMalformedInput(t *testing.T) {
	got := run(t, &fakeBackend{}, "{nope}\n")
	if got[0]["error"].(map[string]any)["code"] != float64(-32700) {
		t.Fatalf("response %#v", got[0])
	}
}

func TestBackendFailureAndTruncation(t *testing.T) {
	backend := &fakeBackend{ask: func(context.Context, string, string) (string, string, error) {
		return "", "", errors.New("backend unavailable")
	}}
	got := run(t, backend, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"muse_ask","arguments":{"prompt":"x"}}}`+"\n")
	if got[0]["result"].(map[string]any)["isError"] != true {
		t.Fatalf("response %#v", got)
	}
	backend.ask = func(context.Context, string, string) (string, string, error) { panic("backend panic") }
	got = run(t, backend, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"muse_ask","arguments":{"prompt":"x"}}}`+"\n")
	if got[0]["result"].(map[string]any)["isError"] != true {
		t.Fatalf("panic response %#v", got)
	}
	backend.ask = func(context.Context, string, string) (string, string, error) {
		return strings.Repeat("x", MaxToolOutput+100), "s", nil
	}
	got = run(t, backend, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"muse_ask","arguments":{"prompt":"x"}}}`+"\n")
	text := got[0]["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	if len(text) > MaxToolOutput || !strings.HasSuffix(text, "…[truncated]") {
		t.Fatalf("length/suffix %d %q", len(text), text[len(text)-20:])
	}
}

func TestServerRejectsNilBackend(t *testing.T) {
	if err := (&Server{}).Serve(context.Background(), strings.NewReader(""), &strings.Builder{}); err == nil {
		t.Fatal("expected error")
	}
}

func TestOversizedLineRejectedAndServing(t *testing.T) {
	big := `{"jsonrpc":"2.0","id":1,"method":"ping","params":"` + strings.Repeat("a", MaxLineBytes) + `"}` + "\n"
	got := run(t, &fakeBackend{}, big+`{"jsonrpc":"2.0","id":2,"method":"ping"}`+"\n")
	if len(got) != 2 {
		t.Fatalf("got %d responses: %v", len(got), got)
	}
	if code := got[0]["error"].(map[string]any)["code"]; code != float64(-32600) {
		t.Fatalf("first: %v", got[0])
	}
	if got[1]["id"] != float64(2) || got[1]["error"] != nil {
		t.Fatalf("second: %v", got[1])
	}
}

func TestToolCallsCapped(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{}, MaxInFlightCalls)
	backend := &fakeBackend{ask: func(ctx context.Context, _, _ string) (string, string, error) {
		started <- struct{}{}
		select {
		case <-release:
		case <-ctx.Done():
		}
		return "ok", "s", nil
	}}
	var input strings.Builder
	for i := 1; i <= MaxInFlightCalls; i++ {
		input.WriteString(`{"jsonrpc":"2.0","id":` + string(rune('0'+i)) + `,"method":"tools/call","params":{"name":"muse_ask","arguments":{"prompt":"x"}}}` + "\n")
	}
	pr, pw := io.Pipe()
	or, ow := io.Pipe()
	done := make(chan error, 1)
	go func() {
		done <- (&Server{Backend: backend}).Serve(context.Background(), pr, ow)
		_ = ow.Close()
	}()
	replies := bufio.NewScanner(or)
	_, _ = io.WriteString(pw, input.String())
	for i := 0; i < MaxInFlightCalls; i++ {
		<-started
	}
	_, _ = io.WriteString(pw, `{"jsonrpc":"2.0","id":99,"method":"tools/call","params":{"name":"muse_ask","arguments":{"prompt":"x"}}}`+"\n")
	// Every slot is held, so the only reply that can arrive now is the rejection.
	if !replies.Scan() || !strings.Contains(replies.Text(), "server busy") || !strings.Contains(replies.Text(), `"id":99`) {
		t.Fatalf("first reply: %q", replies.Text())
	}
	close(release)
	_ = pw.Close()
	for replies.Scan() {
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestFinishedCallsFreeTheirSlot(t *testing.T) {
	inReader, inWriter := io.Pipe()
	outReader, outWriter := io.Pipe()
	done := make(chan error, 1)
	go func() {
		done <- (&Server{Backend: &fakeBackend{}}).Serve(context.Background(), inReader, outWriter)
		_ = outWriter.Close()
	}()
	replies := bufio.NewScanner(outReader)
	for i := 0; i < MaxInFlightCalls*3; i++ {
		call := fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"muse_ask","arguments":{"prompt":"hi"}}}`+"\n", i)
		if _, err := io.WriteString(inWriter, call); err != nil {
			t.Fatal(err)
		}
		if !replies.Scan() {
			t.Fatalf("call %d: no reply: %v", i, replies.Err())
		}
		if strings.Contains(replies.Text(), "server busy") {
			t.Fatalf("call %d rejected although earlier calls finished: %s", i, replies.Text())
		}
	}
	_ = inWriter.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestInitializeResultReportsServerVersion(t *testing.T) {
	for _, tc := range []struct{ in, want string }{{"0.1.1", "0.1.1"}, {"", "dev"}} {
		info := initializeResult(nil, tc.in)["serverInfo"].(map[string]string)
		if info["name"] != "musechat" || info["version"] != tc.want {
			t.Fatalf("serverInfo for %q = %v, want version %q", tc.in, info, tc.want)
		}
	}
}
