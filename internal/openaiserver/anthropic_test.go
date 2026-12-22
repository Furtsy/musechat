package openaiserver

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func anthropicPost(t *testing.T, url, key, body string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest("POST", url+"/v1/messages", strings.NewReader(body))
	if key != "" {
		req.Header.Set("X-Api-Key", key)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

func TestMessagesNonStreaming(t *testing.T) {
	f := &fakeAsker{reply: "hello back"}
	ts := newTest(t, f, time.Second)
	resp := anthropicPost(t, ts.URL, testKey, `{"model":"x","max_tokens":10,"system":[{"type":"text","text":"be brief"}],"messages":[{"role":"user","content":[{"type":"text","text":"hi"}]}]}`)
	if resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	var out struct {
		Type       string `json:"type"`
		Role       string `json:"role"`
		StopReason string `json:"stop_reason"`
		Content    []struct{ Type, Text string }
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if out.Type != "message" || out.Role != "assistant" || out.StopReason != "end_turn" || len(out.Content) != 1 || out.Content[0].Text != "hello back" {
		t.Fatalf("body = %+v", out)
	}
	if !strings.Contains(f.prompt, "be brief") || !strings.HasSuffix(f.prompt, "hi") {
		t.Fatalf("system prompt not forwarded: %q", f.prompt)
	}
	if resp.Header.Get(sessionHeader) != "sess-1" {
		t.Fatalf("session header = %q", resp.Header.Get(sessionHeader))
	}
}

func TestMessagesRequiresKey(t *testing.T) {
	ts := newTest(t, &fakeAsker{reply: "x"}, time.Second)
	if resp := anthropicPost(t, ts.URL, "", `{"messages":[{"role":"user","content":"hi"}]}`); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status %d, want 401", resp.StatusCode)
	}
	if resp := anthropicPost(t, ts.URL, "wrong", `{"messages":[{"role":"user","content":"hi"}]}`); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong key: status %d, want 401", resp.StatusCode)
	}
}

func TestMessagesErrorsUseAnthropicShape(t *testing.T) {
	ts := newTest(t, &fakeAsker{reply: "x"}, time.Second)
	resp := anthropicPost(t, ts.URL, testKey, `{"messages":[]}`)
	if resp.StatusCode != 400 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	var out struct {
		Type  string `json:"type"`
		Error struct{ Type, Message string }
	}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	if out.Type != "error" || out.Error.Type != "invalid_request_error" || out.Error.Message == "" {
		t.Fatalf("error body = %+v", out)
	}
}

func TestMessagesStreamingEvents(t *testing.T) {
	ts := newTest(t, &fakeAsker{deltas: []string{"Hel", "lo"}, reply: "Hello there"}, time.Second)
	resp := anthropicPost(t, ts.URL, testKey, `{"stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	raw, _ := io.ReadAll(resp.Body)
	body := string(raw)
	var order []string
	var text strings.Builder
	for _, block := range strings.Split(strings.TrimSpace(body), "\n\n") {
		lines := strings.SplitN(block, "\n", 2)
		order = append(order, strings.TrimPrefix(lines[0], "event: "))
		var ev struct {
			Delta struct{ Text string } `json:"delta"`
		}
		if len(lines) == 2 {
			_ = json.Unmarshal([]byte(strings.TrimPrefix(lines[1], "data: ")), &ev)
		}
		text.WriteString(ev.Delta.Text)
	}
	want := []string{"message_start", "content_block_start", "content_block_delta", "content_block_delta", "content_block_delta", "content_block_stop", "message_delta", "message_stop"}
	if strings.Join(order, ",") != strings.Join(want, ",") {
		t.Fatalf("events = %v\n%s", order, body)
	}
	if text.String() != "Hello there" {
		t.Fatalf("streamed text = %q", text.String())
	}
}

func TestMessagesBackendErrorBeforeOutput(t *testing.T) {
	ts := newTest(t, &fakeAsker{err: io.ErrUnexpectedEOF}, time.Second)
	resp := anthropicPost(t, ts.URL, testKey, `{"messages":[{"role":"user","content":"hi"}]}`)
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("status %d, want 502", resp.StatusCode)
	}
	var out struct{ Type string }
	_ = json.NewDecoder(resp.Body).Decode(&out)
	if out.Type != "error" {
		t.Fatalf("body type = %q", out.Type)
	}
}
