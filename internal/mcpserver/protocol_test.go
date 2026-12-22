package mcpserver

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func nextLine(t *testing.T, lines <-chan map[string]any) map[string]any {
	t.Helper()
	select {
	case line, ok := <-lines:
		if !ok {
			t.Fatal("MCP output closed before the expected message")
		}
		return line
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for MCP output")
		return nil
	}
}

// startPipeServer runs s.Serve on pipes and decodes each output line.
func startPipeServer(t *testing.T, s *Server) (*io.PipeWriter, <-chan map[string]any, <-chan error) {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	done := make(chan error, 1)
	go func() {
		err := s.Serve(ctx, inR, outW)
		_ = outW.Close()
		done <- err
	}()
	t.Cleanup(func() {
		cancel()
		_ = inW.Close()
		_ = outR.Close()
	})
	lines := make(chan map[string]any, 64)
	go func() {
		defer close(lines)
		sc := bufio.NewScanner(outR)
		for sc.Scan() {
			text := strings.TrimSpace(sc.Text())
			if text == "" {
				continue
			}
			var msg map[string]any
			if err := json.Unmarshal([]byte(text), &msg); err != nil {
				t.Errorf("invalid JSON-RPC line %q: %v", text, err)
				continue
			}
			lines <- msg
		}
	}()
	return inW, lines, done
}

func TestNotificationsReceiveNoResponse(t *testing.T) {
	input := strings.Join([]string{
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":99}}`,
		`{"jsonrpc":"2.0","method":"notifications/unknown","params":{}}`,
		`{"jsonrpc":"2.0","method":"ping"}`,
		`{"jsonrpc":"2.0","id":1,"method":"ping"}`,
	}, "\n") + "\n"
	got := run(t, &fakeBackend{}, input)
	if len(got) != 1 {
		t.Fatalf("got %d messages, want only the ping response: %#v", len(got), got)
	}
	if got[0]["id"] != float64(1) || got[0]["error"] != nil {
		t.Fatalf("response = %#v", got[0])
	}
}

func TestProgressNotificationsStdio(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	backend := &fakeBackend{ask: func(ctx context.Context, _, _ string) (string, string, error) {
		close(started)
		select {
		case <-release:
			return "answer", "session-new", nil
		case <-ctx.Done():
			return "", "", ctx.Err()
		}
	}}
	srv := &Server{Backend: backend, ProgressInterval: 5 * time.Millisecond}
	inW, lines, done := startPipeServer(t, srv)
	if _, err := io.WriteString(inW, `{"jsonrpc":"2.0","id":"call-1","method":"tools/call","params":{"_meta":{"progressToken":"p1"},"name":"muse_ask","arguments":{"prompt":"hi"}}}`+"\n"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("backend ask did not start")
	}

	progressCount := 0
	lastProgress := -1.0
	for progressCount < 2 {
		msg := nextLine(t, lines)
		if msg["method"] != "notifications/progress" {
			t.Fatalf("expected progress notification, got %#v", msg)
		}
		if _, hasID := msg["id"]; hasID {
			t.Fatalf("notification must not carry an id: %#v", msg)
		}
		params, ok := msg["params"].(map[string]any)
		if !ok || params["progressToken"] != "p1" {
			t.Fatalf("progress params = %#v", msg["params"])
		}
		p, ok := params["progress"].(float64)
		if !ok || p < 0 || p <= lastProgress {
			t.Fatalf("progress must be present and strictly increasing: %#v (last %v)", params, lastProgress)
		}
		lastProgress = p
		progressCount++
	}
	close(release)

	var final map[string]any
	for i := 0; final == nil; i++ {
		if i > 20 {
			t.Fatal("too many notifications before the final response")
		}
		msg := nextLine(t, lines)
		if msg["method"] == "notifications/progress" {
			if _, hasID := msg["id"]; hasID {
				t.Fatalf("notification must not carry an id: %#v", msg)
			}
			params := msg["params"].(map[string]any)
			p := params["progress"].(float64)
			if params["progressToken"] != "p1" || p <= lastProgress {
				t.Fatalf("progress after release = %#v (last %v)", params, lastProgress)
			}
			lastProgress = p
			continue
		}
		final = msg
	}
	if final["id"] != "call-1" {
		t.Fatalf("final id = %#v", final["id"])
	}
	result, ok := final["result"].(map[string]any)
	if !ok || result["isError"] == true {
		t.Fatalf("final result = %#v", final["result"])
	}
	content := result["content"].([]any)[0].(map[string]any)
	if content["text"] != "answer" {
		t.Fatalf("content = %#v", content)
	}

	_ = inW.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Serve did not stop")
	}
	for msg := range lines {
		t.Fatalf("message after final response: %#v", msg)
	}
}

func TestProgressTokenShapesStdio(t *testing.T) {
	t.Run("numeric", func(t *testing.T) {
		got := run(t, &fakeBackend{}, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"_meta":{"progressToken":7},"name":"muse_chats","arguments":{}}}`+"\n")
		if len(got) < 2 {
			t.Fatalf("expected progress then response: %#v", got)
		}
		for _, msg := range got[:len(got)-1] {
			if msg["method"] != "notifications/progress" {
				t.Fatalf("unexpected message before response: %#v", msg)
			}
			if _, hasID := msg["id"]; hasID {
				t.Fatalf("notification has id: %#v", msg)
			}
			params := msg["params"].(map[string]any)
			if params["progressToken"] != float64(7) {
				t.Fatalf("progressToken = %#v", params["progressToken"])
			}
			if p, ok := params["progress"].(float64); !ok || p < 0 {
				t.Fatalf("progress = %#v", params["progress"])
			}
		}
		last := got[len(got)-1]
		if last["id"] != float64(1) || last["error"] != nil {
			t.Fatalf("response = %#v", last)
		}
	})
	t.Run("invalid token ignored", func(t *testing.T) {
		got := run(t, &fakeBackend{}, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"_meta":{"progressToken":{"bad":true}},"name":"muse_chats","arguments":{}}}`+"\n")
		if len(got) != 1 || got[0]["id"] != float64(2) {
			t.Fatalf("expected only the tool response, got %#v", got)
		}
	})
}

func TestCancellationNotificationCancelsInFlightCall(t *testing.T) {
	started := make(chan struct{})
	canceled := make(chan struct{})
	backend := &fakeBackend{ask: func(ctx context.Context, _, _ string) (string, string, error) {
		close(started)
		<-ctx.Done()
		close(canceled)
		return "", "", ctx.Err()
	}}
	inW, lines, done := startPipeServer(t, &Server{Backend: backend})
	if _, err := io.WriteString(inW, `{"jsonrpc":"2.0","id":"cancel-me","method":"tools/call","params":{"name":"muse_ask","arguments":{"prompt":"hi"}}}`+"\n"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("backend ask did not start")
	}
	if _, err := io.WriteString(inW, `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId": "cancel-me"}}`+"\n"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-canceled:
	case <-time.After(3 * time.Second):
		t.Fatal("in-flight request context was not cancelled")
	}
	msg := nextLine(t, lines)
	if msg["id"] != "cancel-me" {
		t.Fatalf("expected cancellation response for request, got %#v", msg)
	}
	result, ok := msg["result"].(map[string]any)
	if !ok || result["isError"] != true {
		t.Fatalf("cancelled tool result = %#v", msg)
	}

	_ = inW.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Serve did not stop")
	}
	for msg := range lines {
		t.Fatalf("unexpected extra message (notification replies are forbidden): %#v", msg)
	}
}

func TestStructuredContentForListTools(t *testing.T) {
	cases := []struct {
		name, key, arguments string
	}{
		{"muse_chats", "chats", `{}`},
		{"muse_history", "messages", `{"session_id":"c1"}`},
		{"muse_search", "hits", `{"query":"muse"}`},
		{"muse_export", "files", `{}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			input := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + tc.name + `","arguments":` + tc.arguments + `}}` + "\n"
			got := run(t, &fakeBackend{}, input)
			result := got[0]["result"].(map[string]any)
			structured, ok := result["structuredContent"].(map[string]any)
			if !ok {
				t.Fatalf("structuredContent missing: %#v", result)
			}
			if _, ok := structured[tc.key]; !ok {
				t.Fatalf("structuredContent lacks %q: %#v", tc.key, structured)
			}
			if structured["count"] != float64(1) {
				t.Fatalf("count = %#v", structured["count"])
			}
			text := result["content"].([]any)[0].(map[string]any)["text"].(string)
			var decoded any
			if err := json.Unmarshal([]byte(text), &decoded); err != nil {
				t.Fatalf("text content is not the JSON payload: %v (%q)", err, text)
			}
		})
	}
}

func TestTruncateIsUTF8SafeAndOmitsStructuredContent(t *testing.T) {
	for _, big := range []string{
		strings.Repeat("é", MaxToolOutput),
		strings.Repeat("😀", MaxToolOutput),
	} {
		got := truncate(big)
		if len(got) > MaxToolOutput || !utf8.ValidString(got) || !strings.HasSuffix(got, "…[truncated]") {
			t.Fatalf("truncate: len=%d valid=%v suffix=%v", len(got), utf8.ValidString(got), strings.HasSuffix(got, "…[truncated]"))
		}
	}

	res := listResult([]Chat{{ID: "c1", Title: strings.Repeat("😀", MaxToolOutput)}}, "chats", 1)
	if res.StructuredContent != nil {
		t.Fatalf("truncated list must omit structuredContent: %#v", res.StructuredContent)
	}
	text := res.Content[0].Text
	if len(text) > MaxToolOutput || !utf8.ValidString(text) || !strings.HasSuffix(text, "…[truncated]") {
		t.Fatalf("list text: len=%d valid=%v", len(text), utf8.ValidString(text))
	}
}

func TestHTTPNotificationsGet202NoBody(t *testing.T) {
	ts := httpServer(t, &fakeBackend{})
	for _, body := range []string{
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}`,
		`{"jsonrpc":"2.0","method":"notifications/unknown"}`,
	} {
		resp := mcpPost(t, ts, "secret", "", body)
		if resp.StatusCode != http.StatusAccepted {
			t.Fatalf("%s: status = %d, want 202", body, resp.StatusCode)
		}
		if out := readHTTP(t, resp); strings.TrimSpace(out) != "" {
			t.Fatalf("%s: notification got body %q", body, out)
		}
	}
}

func TestHTTPSSEProgressNotificationsValid(t *testing.T) {
	ts := httpServer(t, &fakeBackend{})
	body := `{"jsonrpc":"2.0","id":"sse-1","method":"tools/call","params":{"_meta":{"progressToken":17},"name":"muse_chats","arguments":{}}}`
	resp := mcpPost(t, ts, "secret", "text/event-stream", body)
	out := readHTTP(t, resp)

	var events []map[string]any
	for _, line := range strings.Split(out, "\n") {
		payload, ok := strings.CutPrefix(line, "data: ")
		if !ok {
			continue
		}
		var msg map[string]any
		if err := json.Unmarshal([]byte(payload), &msg); err != nil {
			t.Fatalf("bad SSE data %q: %v", payload, err)
		}
		events = append(events, msg)
	}
	if len(events) < 3 {
		t.Fatalf("expected progress notifications and response, got %#v", events)
	}
	last := events[len(events)-1]
	if last["id"] != "sse-1" || last["error"] != nil {
		t.Fatalf("final event = %#v", last)
	}
	lastProgress := -1.0
	progressEvents := 0
	for _, msg := range events[:len(events)-1] {
		if msg["method"] != "notifications/progress" {
			t.Fatalf("unexpected event before response: %#v", msg)
		}
		if _, hasID := msg["id"]; hasID {
			t.Fatalf("progress notification has id: %#v", msg)
		}
		params := msg["params"].(map[string]any)
		if params["progressToken"] != float64(17) {
			t.Fatalf("progressToken = %#v", params["progressToken"])
		}
		p, ok := params["progress"].(float64)
		if !ok || p < 0 || p <= lastProgress {
			t.Fatalf("progress must increase: %#v (last %v)", params, lastProgress)
		}
		lastProgress = p
		progressEvents++
	}
	if progressEvents < 2 {
		t.Fatalf("expected start and finish progress, got %d", progressEvents)
	}
}

func TestBatchArrayIsInvalidRequestStdio(t *testing.T) {
	got := run(t, &fakeBackend{}, `[{"jsonrpc":"2.0","id":1,"method":"ping"}]`+"\n")
	if len(got) != 1 {
		t.Fatalf("got %d responses: %#v", len(got), got)
	}
	code := got[0]["error"].(map[string]any)["code"]
	if code != float64(-32600) {
		t.Fatalf("batch error code = %#v, want -32600", code)
	}
}

func TestLargeIntegerIDPreservedStdio(t *testing.T) {
	var out strings.Builder
	input := `{"jsonrpc":"2.0","id":9007199254740993,"method":"ping"}` + "\n"
	if err := (&Server{Backend: &fakeBackend{}}).Serve(context.Background(), strings.NewReader(input), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"id":9007199254740993`) {
		t.Fatalf("large id was not echoed exactly: %s", out.String())
	}
}

func TestShortErrorTruncatesUTF8Safe(t *testing.T) {
	for _, msg := range []string{
		strings.Repeat("x", 199) + "ş",
		strings.Repeat("ş", 150),
		strings.Repeat("😀", 80),
	} {
		got := shortError(errors.New(msg))
		if len(got) > 200 || !utf8.ValidString(got) {
			t.Fatalf("shortError: len=%d valid=%v", len(got), utf8.ValidString(got))
		}
	}
	if got := shortError(errors.New("   ")); got != "backend error" {
		t.Fatalf("blank error = %q, want backend error", got)
	}
}
