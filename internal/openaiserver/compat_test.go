package openaiserver

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type anthropicErrorBody struct {
	Type  string `json:"type"`
	Error struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"error"`
}

func decodeAnthropicError(t *testing.T, resp *http.Response) anthropicErrorBody {
	t.Helper()
	var body anthropicErrorBody
	raw, _ := io.ReadAll(resp.Body)
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("error body is not JSON: %v: %s", err, raw)
	}
	return body
}

func anthropicPathRequest(t *testing.T, method, url, key, body string) *http.Response {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, url, reader)
	if err != nil {
		t.Fatal(err)
	}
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

func TestCountTokensMatchesMessagesUsage(t *testing.T) {
	fake := &fakeAsker{reply: "hello back"}
	ts := newTest(t, fake, time.Second)
	body := `{"model":"claude-x","max_tokens":10,"system":[{"type":"text","text":"be brief"}],"messages":[{"role":"user","content":[{"type":"text","text":"hello world"}]}]}`
	resp := anthropicPathRequest(t, "POST", ts.URL+"/v1/messages/count_tokens", testKey, body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("count_tokens status = %d body = %s", resp.StatusCode, readBody(t, resp))
	}
	var counted struct {
		InputTokens int `json:"input_tokens"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&counted); err != nil {
		t.Fatal(err)
	}
	if counted.InputTokens <= 0 {
		t.Fatalf("input_tokens = %d, want > 0", counted.InputTokens)
	}
	if fake.prompt != "" || fake.session != "" {
		t.Fatalf("count_tokens reached the backend: prompt=%q session=%q", fake.prompt, fake.session)
	}

	msgResp := anthropicPost(t, ts.URL, testKey, body)
	if msgResp.StatusCode != http.StatusOK {
		t.Fatalf("messages status = %d", msgResp.StatusCode)
	}
	var message struct {
		Usage struct {
			InputTokens int `json:"input_tokens"`
		} `json:"usage"`
	}
	if err := json.NewDecoder(msgResp.Body).Decode(&message); err != nil {
		t.Fatal(err)
	}
	if counted.InputTokens != message.Usage.InputTokens {
		t.Fatalf("count_tokens = %d, messages usage.input_tokens = %d", counted.InputTokens, message.Usage.InputTokens)
	}
}

func TestCountTokensRejectsRichContentAndToolsWhenEmulationOff(t *testing.T) {
	ts := newTest(t, &fakeAsker{}, time.Second)
	url := ts.URL + "/v1/messages/count_tokens"
	cases := map[string]string{
		"tools":       `{"model":"claude-x","messages":[{"role":"user","content":"hello"}],"tools":[{"name":"get_weather","input_schema":{"type":"object"}}]}`,
		"tool_choice": `{"model":"claude-x","messages":[{"role":"user","content":"hello"}],"tool_choice":{"type":"auto"}}`,
		"thinking":    `{"model":"claude-x","messages":[{"role":"user","content":[{"type":"thinking","thinking":"secret"}]}]}`,
		"tool_use":    `{"model":"claude-x","messages":[{"role":"user","content":"hi"},{"role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"get_weather","input":{}}]},{"role":"user","content":"next"}]}`,
		"tool_result": `{"model":"claude-x","messages":[{"role":"user","content":"hi"},{"role":"assistant","content":"ok"},{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"Sunny"}]}]}`,
	}
	for name, payload := range cases {
		t.Run(name, func(t *testing.T) {
			resp := anthropicPathRequest(t, "POST", url, testKey, payload)
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("status = %d body = %s", resp.StatusCode, readBody(t, resp))
			}
			body := decodeAnthropicError(t, resp)
			if body.Type != "error" || body.Error.Type != "invalid_request_error" || body.Error.Message == "" {
				t.Fatalf("error = %+v", body)
			}
		})
	}
}

func TestCountTokensAcceptsRichContentAndToolsWithEmulation(t *testing.T) {
	fake := &fakeAsker{reply: "ok"}
	ts := newEmulateTest(t, fake, time.Second)
	url := ts.URL + "/v1/messages/count_tokens"
	count := func(body string) int {
		t.Helper()
		resp := anthropicPathRequest(t, "POST", url, testKey, body)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d body = %s", resp.StatusCode, readBody(t, resp))
		}
		var out struct {
			InputTokens int `json:"input_tokens"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		return out.InputTokens
	}
	base := count(`{"model":"claude-x","messages":[{"role":"user","content":"hello"}]}`)
	rich := count(`{
		"model":"claude-x",
		"system":"You are helpful.",
		"messages":[
			{"role":"user","content":[
				{"type":"text","text":"What is the weather?"},
				{"type":"thinking","thinking":"I should call the weather tool.","signature":"sig"},
				{"type":"tool_use","id":"toolu_1","name":"get_weather","input":{"city":"Ankara"}}
			]},
			{"role":"assistant","content":[{"type":"text","text":"Checking."}]},
			{"role":"user","content":[
				{"type":"tool_result","tool_use_id":"toolu_1","content":[{"type":"text","text":"Sunny, 25C"}]}
			]}
		],
		"tools":[{
			"name":"get_weather",
			"description":"Look up the weather for a city.",
			"input_schema":{"type":"object","properties":{"city":{"type":"string"}},"required":["city"]}
		}]
	}`)
	withTools := count(`{
		"model":"claude-x",
		"messages":[{"role":"user","content":"hello"}],
		"tools":[{"name":"get_weather","description":"Look up the weather for a city.","input_schema":{"type":"object"}}]
	}`)
	if rich <= base {
		t.Fatalf("rich count = %d, want > base %d", rich, base)
	}
	if withTools <= base {
		t.Fatalf("tools count = %d, want > base %d", withTools, base)
	}

	// count_tokens must include the same emulation preamble+tool prompt that
	// /v1/messages sends, so its estimate matches usage.input_tokens.
	parityBody := `{"model":"claude-x","max_tokens":10,"system":"be brief","messages":[{"role":"user","content":"hello"}],"tools":[{"name":"get_weather","description":"Look up the weather.","input_schema":{"type":"object"}}]}`
	counted := count(parityBody)
	msgResp := anthropicPost(t, ts.URL, testKey, parityBody)
	if msgResp.StatusCode != http.StatusOK {
		t.Fatalf("messages status = %d body = %s", msgResp.StatusCode, readBody(t, msgResp))
	}
	var message struct {
		Usage struct {
			InputTokens int `json:"input_tokens"`
		} `json:"usage"`
	}
	if err := json.NewDecoder(msgResp.Body).Decode(&message); err != nil {
		t.Fatal(err)
	}
	if counted != message.Usage.InputTokens {
		t.Fatalf("count_tokens = %d, messages usage.input_tokens = %d", counted, message.Usage.InputTokens)
	}
	if !strings.Contains(fake.prompt, "Tool calling is emulated") {
		t.Fatalf("messages prompt missing emulation preamble:\n%s", fake.prompt)
	}
}

func TestCountTokensRejectsBadRequests(t *testing.T) {
	fake := &fakeAsker{reply: "x"}
	ts := newTest(t, fake, time.Second)
	url := ts.URL + "/v1/messages/count_tokens"

	resp := anthropicPathRequest(t, "POST", url, "", `{"messages":[{"role":"user","content":"hi"}]}`)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d", resp.StatusCode)
	}
	if resp.Header.Get("WWW-Authenticate") != "Bearer" {
		t.Fatalf("WWW-Authenticate = %q", resp.Header.Get("WWW-Authenticate"))
	}
	body := decodeAnthropicError(t, resp)
	if body.Type != "error" || body.Error.Type != "authentication_error" || body.Error.Message == "" {
		t.Fatalf("auth error = %+v", body)
	}

	resp = anthropicPathRequest(t, "GET", url, testKey, "")
	if resp.StatusCode != http.StatusMethodNotAllowed || resp.Header.Get("Allow") != "POST" {
		t.Fatalf("GET status = %d allow = %q", resp.StatusCode, resp.Header.Get("Allow"))
	}
	body = decodeAnthropicError(t, resp)
	if body.Type != "error" || body.Error.Type != "invalid_request_error" {
		t.Fatalf("method error = %+v", body)
	}

	resp = anthropicPathRequest(t, "POST", url, testKey, `not json`)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad json status = %d", resp.StatusCode)
	}
	body = decodeAnthropicError(t, resp)
	if body.Type != "error" || body.Error.Type != "invalid_request_error" {
		t.Fatalf("bad json error = %+v", body)
	}

	big := `{"messages":[{"role":"user","content":"` + strings.Repeat("a", MaxBodyBytes) + `"}]}`
	resp = anthropicPathRequest(t, "POST", url, testKey, big)
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized status = %d", resp.StatusCode)
	}
	body = decodeAnthropicError(t, resp)
	if body.Type != "error" || body.Error.Type != "request_too_large" {
		t.Fatalf("oversized error = %+v", body)
	}

	for name, payload := range map[string]string{
		"empty messages":   `{"messages":[]}`,
		"missing role":     `{"messages":[{"content":"hi"}]}`,
		"bad content type": `{"messages":[{"role":"user","content":42}]}`,
		"bad block type":   `{"messages":[{"role":"user","content":[{"type":"image","source":{}}]}]}`,
		"missing block":    `{"messages":[{"role":"user","content":[{"text":"hi"}]}]}`,
		"bad tools":        `{"messages":[{"role":"user","content":"hi"}],"tools":{"name":"x"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			resp := anthropicPathRequest(t, "POST", url, testKey, payload)
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("status = %d body = %s", resp.StatusCode, readBody(t, resp))
			}
			body := decodeAnthropicError(t, resp)
			if body.Type != "error" || body.Error.Type != "invalid_request_error" || body.Error.Message == "" {
				t.Fatalf("error = %+v", body)
			}
		})
	}
	if fake.prompt != "" {
		t.Fatalf("rejected count_tokens reached backend: %q", fake.prompt)
	}
}
