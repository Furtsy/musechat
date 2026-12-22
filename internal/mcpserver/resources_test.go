package mcpserver

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func rpcResult(t *testing.T, backend Backend, body string) map[string]any {
	t.Helper()
	got := run(t, backend, body+"\n")
	if len(got) != 1 {
		t.Fatalf("got %d responses", len(got))
	}
	result, _ := got[0]["result"].(map[string]any)
	if result == nil {
		t.Fatalf("missing result: %#v", got[0])
	}
	return result
}

func rpcFailure(t *testing.T, backend Backend, body string) map[string]any {
	t.Helper()
	got := run(t, backend, body+"\n")
	if len(got) != 1 {
		t.Fatalf("got %d responses", len(got))
	}
	rerr, _ := got[0]["error"].(map[string]any)
	if rerr == nil {
		t.Fatalf("missing error: %#v", got[0])
	}
	return rerr
}

func TestResourcesListAndTemplates(t *testing.T) {
	backend := &fakeBackend{chats: func(context.Context, int) ([]Chat, error) {
		return []Chat{
			{ID: "c1", Title: "  Trip   planning ", UpdatedAt: "today"},
			{ID: "", Title: "skip"},
			{ID: "bad/id", Title: "skip too"},
		}, nil
	}}
	result := rpcResult(t, backend, `{"jsonrpc":"2.0","id":1,"method":"resources/list"}`)
	resources := result["resources"].([]any)
	if len(resources) != 1 {
		t.Fatalf("resources: %#v", resources)
	}
	first := resources[0].(map[string]any)
	if first["uri"] != "muse://chat/c1" || first["name"] != "Trip planning" || first["mimeType"] != "text/markdown" {
		t.Fatalf("resource: %#v", first)
	}
	if description, _ := first["description"].(string); !strings.Contains(description, "today") {
		t.Fatalf("description: %#v", first)
	}

	templates := rpcResult(t, backend, `{"jsonrpc":"2.0","id":2,"method":"resources/templates/list"}`)
	list := templates["resourceTemplates"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["uriTemplate"] != "muse://chat/{id}" {
		t.Fatalf("templates: %#v", templates)
	}
}

func TestResourcesRead(t *testing.T) {
	backend := &fakeBackend{history: func(_ context.Context, session string, limit int) ([]Message, error) {
		if session != "c1" {
			t.Fatalf("session = %q", session)
		}
		if limit != maxHistoryLimit {
			t.Fatalf("limit = %d", limit)
		}
		return []Message{
			{Role: "user", Text: "what is muse"},
			{Role: "assistant", Text: "a chat assistant"},
		}, nil
	}}
	result := rpcResult(t, backend, `{"jsonrpc":"2.0","id":1,"method":"resources/read","params":{"uri":"muse://chat/c1"}}`)
	contents := result["contents"].([]any)
	if len(contents) != 1 {
		t.Fatalf("contents: %#v", contents)
	}
	first := contents[0].(map[string]any)
	if first["mimeType"] != "text/markdown" {
		t.Fatalf("mime: %#v", first)
	}
	text := first["text"].(string)
	for _, want := range []string{"# Muse chat", "Session: `c1`", "## User", "what is muse", "## Muse", "a chat assistant"} {
		if !strings.Contains(text, want) {
			t.Fatalf("text missing %q: %s", want, text)
		}
	}
}

func TestResourcesErrors(t *testing.T) {
	backend := &fakeBackend{history: func(context.Context, string, int) ([]Message, error) {
		return nil, nil
	}}
	cases := []struct {
		name string
		body string
		code float64
	}{
		{"missing uri", `{"jsonrpc":"2.0","id":1,"method":"resources/read","params":{}}`, -32602},
		{"bad uri", `{"jsonrpc":"2.0","id":1,"method":"resources/read","params":{"uri":"https://example.com"}}`, -32602},
		{"unknown chat", `{"jsonrpc":"2.0","id":1,"method":"resources/read","params":{"uri":"muse://chat/missing"}}`, -32002},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rerr := rpcFailure(t, backend, tc.body)
			if rerr["code"] != tc.code {
				t.Fatalf("code = %#v, want %v", rerr["code"], tc.code)
			}
		})
	}
}

func TestResourceTruncation(t *testing.T) {
	text := truncateResource(strings.Repeat("a", MaxResourceBytes+100))
	if len(text) > MaxResourceBytes || !strings.HasSuffix(text, "…[truncated]") {
		t.Fatalf("len = %d, suffix = %q", len(text), text[len(text)-20:])
	}
}

func TestHTTPResources(t *testing.T) {
	ts := httpServer(t, &fakeBackend{})
	resp := mcpPost(t, ts, "secret", "", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`)
	var init map[string]any
	if err := json.Unmarshal([]byte(readHTTP(t, resp)), &init); err != nil {
		t.Fatal(err)
	}
	capabilities := init["result"].(map[string]any)["capabilities"].(map[string]any)
	if _, ok := capabilities["resources"]; !ok {
		t.Fatalf("capabilities: %#v", capabilities)
	}

	resp = mcpPost(t, ts, "secret", "", `{"jsonrpc":"2.0","id":2,"method":"resources/list"}`)
	var listed map[string]any
	if err := json.Unmarshal([]byte(readHTTP(t, resp)), &listed); err != nil {
		t.Fatal(err)
	}
	resources := listed["result"].(map[string]any)["resources"].([]any)
	if len(resources) != 1 || resources[0].(map[string]any)["uri"] != "muse://chat/c1" {
		t.Fatalf("resources: %#v", resources)
	}

	resp = mcpPost(t, ts, "secret", "", `{"jsonrpc":"2.0","id":3,"method":"resources/read","params":{"uri":"muse://chat/c1"}}`)
	var read map[string]any
	if err := json.Unmarshal([]byte(readHTTP(t, resp)), &read); err != nil {
		t.Fatal(err)
	}
	contents := read["result"].(map[string]any)["contents"].([]any)
	if !strings.Contains(contents[0].(map[string]any)["text"].(string), "what is muse") {
		t.Fatalf("contents: %#v", contents)
	}
}
