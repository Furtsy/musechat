package openaiserver

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func chatJSON(t *testing.T, resp *http.Response) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal([]byte(readBody(t, resp)), &out); err != nil {
		t.Fatalf("not JSON: %v", err)
	}
	return out
}

func errorMessage(body map[string]any) (errType, code, message string) {
	e, _ := body["error"].(map[string]any)
	errType, _ = e["type"].(string)
	code, _ = e["code"].(string)
	message, _ = e["message"].(string)
	return errType, code, message
}

func TestModelsAliasesAndModelEcho(t *testing.T) {
	fake := &fakeAsker{reply: "ok"}
	ts := newTest(t, fake, time.Second)

	models := func() (int, []string) {
		req, _ := http.NewRequest("GET", ts.URL+"/v1/models", nil)
		req.Header.Set("Authorization", "Bearer "+testKey)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		var body struct {
			Object string
			Data   []struct{ ID string }
		}
		if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		ids := make([]string, 0, len(body.Data))
		for _, m := range body.Data {
			ids = append(ids, m.ID)
		}
		return resp.StatusCode, ids
	}
	if status, ids := models(); status != 200 || len(ids) != 3 || !contains(ids, "muse") || !contains(ids, "muse-latest") || !contains(ids, "muse-default") {
		t.Fatalf("models status=%d ids=%v", status, ids)
	}

	// Empty model defaults to muse.
	if body := chatJSON(t, post(t, ts, testKey, `{"messages":[{"role":"user","content":"hi"}]}`, nil)); body["model"] != "muse" {
		t.Fatalf("default model = %v", body["model"])
	}
	// Any client model name is accepted and echoed back.
	if body := chatJSON(t, post(t, ts, testKey, `{"model":"claude-sonnet-4","messages":[{"role":"user","content":"hi"}]}`, nil)); body["model"] != "claude-sonnet-4" {
		t.Fatalf("echoed model = %v", body["model"])
	}
	if body := chatJSON(t, postResponses(t, ts, testKey, `{"model":"gpt-4o-mini","input":"hi"}`, nil)); body["model"] != "gpt-4o-mini" {
		t.Fatalf("responses model = %v", body["model"])
	}
	if body := chatJSON(t, anthropicPost(t, ts.URL, testKey, `{"model":"claude-3-5-sonnet","max_tokens":10,"messages":[{"role":"user","content":"hi"}]}`)); body["model"] != "claude-3-5-sonnet" {
		t.Fatalf("messages model = %v", body["model"])
	}

	// Overlong and non-string model names are rejected before asking Muse.
	tooLong := strings.Repeat("m", maxModelLen+1)
	for _, body := range []string{
		`{"model":"` + tooLong + `","messages":[{"role":"user","content":"hi"}]}`,
		`{"model":42,"messages":[{"role":"user","content":"hi"}]}`,
		`{"model":"bad\u0001name","messages":[{"role":"user","content":"hi"}]}`,
	} {
		resp := post(t, ts, testKey, body, nil)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("model %q: status %d", body[:40], resp.StatusCode)
		}
		_, _, msg := errorMessage(chatJSON(t, resp))
		if msg == "" {
			t.Fatalf("missing error message for %q", body[:40])
		}
	}
}

func contains(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}

func TestEstimateTokens(t *testing.T) {
	if got := estimateTokens(""); got != 0 {
		t.Fatalf("empty = %d", got)
	}
	if got := estimateTokens("   \n\t"); got != 0 {
		t.Fatalf("spaces = %d", got)
	}
	if got := estimateTokens("abcd"); got != 1 {
		t.Fatalf("abcd = %d", got)
	}
	if got := estimateTokens("abcde"); got != 2 {
		t.Fatalf("abcde = %d", got)
	}
	if got := estimateTokens("merhaba dünya"); got < 2 {
		t.Fatalf("unicode = %d", got)
	}
}

func TestChatNonStreamUsageIsEstimated(t *testing.T) {
	fake := &fakeAsker{reply: "hello there"}
	ts := newTest(t, fake, 0)
	body := chatJSON(t, post(t, ts, testKey, `{"messages":[{"role":"user","content":"hi there"}]}`, nil))
	usage, _ := body["usage"].(map[string]any)
	prompt, _ := usage["prompt_tokens"].(float64)
	completion, _ := usage["completion_tokens"].(float64)
	total, _ := usage["total_tokens"].(float64)
	if prompt <= 0 || completion <= 0 || total != prompt+completion {
		t.Fatalf("usage = %v (prompt=%v completion=%v total=%v)", usage, prompt, completion, total)
	}
}

func TestChatStreamIncludeUsage(t *testing.T) {
	fake := &fakeAsker{deltas: []string{"Hel", "lo"}, reply: "Hello there"}
	ts := newTest(t, fake, 0)

	scan := func(body string) []map[string]any {
		var chunks []map[string]any
		sc := bufio.NewScanner(strings.NewReader(body))
		for sc.Scan() {
			line := sc.Text()
			if line == "" {
				continue
			}
			data, ok := strings.CutPrefix(line, "data: ")
			if !ok || data == "[DONE]" {
				continue
			}
			var chunk map[string]any
			if err := json.Unmarshal([]byte(data), &chunk); err != nil {
				t.Fatalf("bad chunk %q: %v", data, err)
			}
			chunks = append(chunks, chunk)
		}
		return chunks
	}

	body := readBody(t, post(t, ts, testKey, `{"stream":true,"stream_options":{"include_usage":true},"messages":[{"role":"user","content":"hi"}]}`, nil))
	chunks := scan(body)
	if len(chunks) < 3 {
		t.Fatalf("chunks = %v", chunks)
	}
	last := chunks[len(chunks)-1]
	choices, _ := last["choices"].([]any)
	if len(choices) != 0 {
		t.Fatalf("usage chunk has choices: %v", last)
	}
	usage, _ := last["usage"].(map[string]any)
	prompt, _ := usage["prompt_tokens"].(float64)
	completion, _ := usage["completion_tokens"].(float64)
	total, _ := usage["total_tokens"].(float64)
	if prompt <= 0 || completion <= 0 || total != prompt+completion {
		t.Fatalf("stream usage = %v", usage)
	}
	if last["x_muse_session"] != "sess-1" {
		t.Fatalf("usage chunk session = %v", last["x_muse_session"])
	}
	stop := chunks[len(chunks)-2]
	stopChoices, _ := stop["choices"].([]any)
	if len(stopChoices) != 1 {
		t.Fatalf("chunk before usage is not the stop chunk: %v", stop)
	}
	first := stopChoices[0].(map[string]any)
	if first["finish_reason"] != "stop" {
		t.Fatalf("finish_reason = %v", first["finish_reason"])
	}
	if !strings.HasSuffix(body, "data: [DONE]\n\n") {
		t.Fatalf("missing [DONE] terminator")
	}

	// Without include_usage no usage chunk is added.
	plain := readBody(t, post(t, ts, testKey, `{"stream":true,"messages":[{"role":"user","content":"hi"}]}`, nil))
	if strings.Contains(plain, `"usage":{`) {
		t.Fatalf("unexpected usage chunk: %s", plain)
	}
}

func TestResponsesUsageIsEstimated(t *testing.T) {
	fake := &fakeAsker{reply: "hello world"}
	ts := newTest(t, fake, 0)
	body := decodeResponses(t, readBody(t, postResponses(t, ts, testKey, `{"input":"hi there"}`, nil)))
	usage, _ := body["usage"].(map[string]any)
	input, _ := usage["input_tokens"].(float64)
	output, _ := usage["output_tokens"].(float64)
	total, _ := usage["total_tokens"].(float64)
	if input <= 0 || output <= 0 || total != input+output {
		t.Fatalf("usage = %v", usage)
	}

	events := readBody(t, postResponses(t, ts, testKey, `{"input":"hi there","stream":true}`, nil))
	for _, block := range strings.Split(events, "\n\n") {
		if !strings.Contains(block, "event: response.completed") {
			continue
		}
		data := block[strings.Index(block, "data: ")+len("data: "):]
		var payload struct {
			Response struct {
				Usage map[string]int `json:"usage"`
			} `json:"response"`
		}
		if err := json.Unmarshal([]byte(data), &payload); err != nil {
			t.Fatal(err)
		}
		if payload.Response.Usage["input_tokens"] <= 0 || payload.Response.Usage["output_tokens"] <= 0 || payload.Response.Usage["total_tokens"] != payload.Response.Usage["input_tokens"]+payload.Response.Usage["output_tokens"] {
			t.Fatalf("stream usage = %v", payload.Response.Usage)
		}
		return
	}
	t.Fatalf("no response.completed event: %s", events)
}

func TestAnthropicUsageIsEstimated(t *testing.T) {
	fake := &fakeAsker{reply: "hello world"}
	ts := newTest(t, fake, time.Second)
	body := chatJSON(t, anthropicPost(t, ts.URL, testKey, `{"model":"claude-x","max_tokens":10,"messages":[{"role":"user","content":"hi there"}]}`))
	usage, _ := body["usage"].(map[string]any)
	in, _ := usage["input_tokens"].(float64)
	out, _ := usage["output_tokens"].(float64)
	if in <= 0 || out <= 0 {
		t.Fatalf("usage = %v", usage)
	}

	raw := readBody(t, anthropicPost(t, ts.URL, testKey, `{"model":"claude-x","stream":true,"messages":[{"role":"user","content":"hi there"}]}`))
	var startUsage, deltaUsage map[string]any
	for _, block := range strings.Split(strings.TrimSpace(raw), "\n\n") {
		lines := strings.SplitN(block, "\n", 2)
		if len(lines) != 2 {
			continue
		}
		name := strings.TrimPrefix(lines[0], "event: ")
		data := strings.TrimPrefix(lines[1], "data: ")
		switch name {
		case "message_start":
			var ev struct {
				Message struct {
					Usage map[string]any `json:"usage"`
				} `json:"message"`
			}
			_ = json.Unmarshal([]byte(data), &ev)
			startUsage = ev.Message.Usage
		case "message_delta":
			var ev struct {
				Usage map[string]any `json:"usage"`
			}
			_ = json.Unmarshal([]byte(data), &ev)
			deltaUsage = ev.Usage
		}
	}
	if got, _ := startUsage["input_tokens"].(float64); got <= 0 {
		t.Fatalf("message_start usage = %v", startUsage)
	}
	if got, _ := deltaUsage["output_tokens"].(float64); got <= 0 {
		t.Fatalf("message_delta usage = %v", deltaUsage)
	}
}

func TestNonTextPartsRejected(t *testing.T) {
	ts := newTest(t, &fakeAsker{reply: "x"}, time.Second)
	cases := []struct {
		name string
		resp *http.Response
	}{
		{"chat image", post(t, ts, testKey, `{"messages":[{"role":"user","content":[{"type":"text","text":"hi"},{"type":"image_url","image_url":{"url":"https://example.com/a.png"}}]}]}`, nil)},
		{"chat audio", post(t, ts, testKey, `{"messages":[{"role":"user","content":[{"type":"input_audio","input_audio":{"data":"x"}}]}]}`, nil)},
		{"chat non-string", post(t, ts, testKey, `{"messages":[{"role":"user","content":42}]}`, nil)},
		{"chat system image", post(t, ts, testKey, `{"messages":[{"role":"system","content":[{"type":"image_url"}]},{"role":"user","content":"hi"}]}`, nil)},
		{"responses image", postResponses(t, ts, testKey, `{"input":[{"role":"user","content":[{"type":"input_text","text":"hi"},{"type":"input_image","image_url":"x"}]}]}`, nil)},
		{"responses non-message item", postResponses(t, ts, testKey, `{"input":[{"type":"function_call","call_id":"c","name":"f","arguments":"{}"}]}`, nil)},
		{"anthropic image", anthropicPost(t, ts.URL, testKey, `{"messages":[{"role":"user","content":[{"type":"text","text":"hi"},{"type":"image","source":{"type":"base64","data":"x"}}]}]}`)},
		{"anthropic system image", anthropicPost(t, ts.URL, testKey, `{"system":[{"type":"image"}],"messages":[{"role":"user","content":"hi"}]}`)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("status = %d body = %s", tc.resp.StatusCode, readBody(t, tc.resp))
			}
			body := chatJSON(t, tc.resp)
			_, _, msg := errorMessage(body)
			if msg == "" {
				t.Fatalf("missing error message: %v", body)
			}
		})
	}
}

func TestChatSystemContentArrayAndParts(t *testing.T) {
	fake := &fakeAsker{reply: "ok"}
	ts := newTest(t, fake, 0)
	resp := post(t, ts, testKey, `{"messages":[{"role":"system","content":[{"type":"text","text":"be brief"}]},{"role":"user","content":[{"type":"text","text":"hello"}]}]}`, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("status = %d body = %s", resp.StatusCode, readBody(t, resp))
	}
	if fake.prompt != "be brief\nuser: hello" {
		t.Fatalf("prompt = %q", fake.prompt)
	}
}

func TestToolsAreRejected(t *testing.T) {
	fake := &fakeAsker{reply: "x"}
	ts := newTest(t, fake, time.Second)
	tools := `[{"type":"function","function":{"name":"get_weather","parameters":{"type":"object"}}}]`
	cases := []struct {
		name string
		resp *http.Response
	}{
		{"chat tools", post(t, ts, testKey, `{"messages":[{"role":"user","content":"hi"}],"tools":`+tools+`}`, nil)},
		{"chat tool_choice", post(t, ts, testKey, `{"messages":[{"role":"user","content":"hi"}],"tool_choice":"auto"}`, nil)},
		{"chat functions", post(t, ts, testKey, `{"messages":[{"role":"user","content":"hi"}],"functions":[{"name":"f"}]}`, nil)},
		{"chat function_call", post(t, ts, testKey, `{"messages":[{"role":"user","content":"hi"}],"function_call":"auto"}`, nil)},
		{"responses tools", postResponses(t, ts, testKey, `{"input":"hi","tools":`+tools+`}`, nil)},
		{"responses tool_choice", postResponses(t, ts, testKey, `{"input":"hi","tool_choice":"auto"}`, nil)},
		{"anthropic tools", anthropicPost(t, ts.URL, testKey, `{"messages":[{"role":"user","content":"hi"}],"tools":`+tools+`}`)},
		{"anthropic tool_choice", anthropicPost(t, ts.URL, testKey, `{"messages":[{"role":"user","content":"hi"}],"tool_choice":{"type":"auto"}}`)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("status = %d body = %s", tc.resp.StatusCode, readBody(t, tc.resp))
			}
			m := tc.resp.Header.Get("Content-Type")
			if m != "application/json" {
				t.Fatalf("content-type = %q", m)
			}
			body := chatJSON(t, tc.resp)
			msg := ""
			if e, ok := body["error"].(map[string]any); ok {
				msg, _ = e["message"].(string)
			}
			if !strings.Contains(msg, "not supported") {
				t.Fatalf("error = %v", body)
			}
		})
	}
	if fake.prompt != "" {
		t.Fatalf("rejected tool request reached the backend: %q", fake.prompt)
	}

	// Empty tool fields are treated as absent.
	if resp := post(t, ts, testKey, `{"messages":[{"role":"user","content":"hi"}],"tools":[],"tool_choice":null,"functions":[]}`, nil); resp.StatusCode != 200 {
		t.Fatalf("empty tools: status = %d body = %s", resp.StatusCode, readBody(t, resp))
	}
	if resp := postResponses(t, ts, testKey, `{"input":"hi","tools":[]}`, nil); resp.StatusCode != 200 {
		t.Fatalf("empty responses tools: status = %d body = %s", resp.StatusCode, readBody(t, resp))
	}
	if resp := anthropicPost(t, ts.URL, testKey, `{"messages":[{"role":"user","content":"hi"}],"tools":[]}`); resp.StatusCode != 200 {
		t.Fatalf("empty anthropic tools: status = %d body = %s", resp.StatusCode, readBody(t, resp))
	}
}

// gateAsker blocks every request until release is closed and records entry.
type gateAsker struct {
	mu      sync.Mutex
	active  int
	maxSeen int
	entered chan string
	release chan struct{}
}

func (g *gateAsker) Ask(ctx context.Context, prompt, session string, onDelta func(string)) (string, string, error) {
	g.mu.Lock()
	g.active++
	if g.active > g.maxSeen {
		g.maxSeen = g.active
	}
	g.mu.Unlock()
	g.entered <- prompt
	select {
	case <-g.release:
	case <-ctx.Done():
		g.mu.Lock()
		g.active--
		g.mu.Unlock()
		return "", "", ctx.Err()
	}
	g.mu.Lock()
	g.active--
	g.mu.Unlock()
	return "reply " + prompt, "sess-1", nil
}

func postStatus(url, body string) (int, string, error) {
	req, err := http.NewRequest("POST", url+"/v1/chat/completions", strings.NewReader(body))
	if err != nil {
		return 0, "", err
	}
	req.Header.Set("Authorization", "Bearer "+testKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer func() { _ = resp.Body.Close() }()
	return resp.StatusCode, resp.Header.Get("Retry-After"), nil
}

func TestMaxConcurrentAllowsParallelBackendRequests(t *testing.T) {
	gate := &gateAsker{entered: make(chan string, 4), release: make(chan struct{})}
	h, err := NewHandler(Config{Asker: gate, APIKey: testKey, QueueWait: 50 * time.Millisecond, MaxConcurrent: 2})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)

	results := make(chan int, 2)
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func(prompt string) {
			status, _, err := postStatus(ts.URL, `{"messages":[{"role":"user","content":"`+prompt+`"}]}`)
			if err != nil {
				errs <- err
				return
			}
			results <- status
		}(string(rune('a' + i)))
	}
	for i := 0; i < 2; i++ {
		select {
		case <-gate.entered:
		case err := <-errs:
			t.Fatal(err)
		case <-time.After(2 * time.Second):
			t.Fatal("two requests did not reach the backend concurrently")
		}
	}
	// Both slots are busy: a third request waits out QueueWait and gets 429.
	if status, retry, err := postStatus(ts.URL, `{"messages":[{"role":"user","content":"c"}]}`); err != nil || status != http.StatusTooManyRequests || retry == "" {
		t.Fatalf("third request: status=%d retry-after=%q err=%v", status, retry, err)
	}
	close(gate.release)
	for i := 0; i < 2; i++ {
		select {
		case status := <-results:
			if status != 200 {
				t.Fatalf("parallel request status = %d", status)
			}
		case err := <-errs:
			t.Fatal(err)
		case <-time.After(2 * time.Second):
			t.Fatal("parallel requests did not finish")
		}
	}
	gate.mu.Lock()
	maxSeen := gate.maxSeen
	gate.mu.Unlock()
	if maxSeen < 2 {
		t.Fatalf("max concurrent asks = %d, want 2", maxSeen)
	}
}

func TestDefaultMaxConcurrentIsOne(t *testing.T) {
	gate := &gateAsker{entered: make(chan string, 2), release: make(chan struct{})}
	h, err := NewHandler(Config{Asker: gate, APIKey: testKey, QueueWait: 50 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	first := make(chan int, 1)
	go func() {
		status, _, err := postStatus(ts.URL, `{"messages":[{"role":"user","content":"a"}]}`)
		if err != nil {
			status = -1
		}
		first <- status
	}()
	select {
	case <-gate.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("first request never reached the backend")
	}
	if status, _, err := postStatus(ts.URL, `{"messages":[{"role":"user","content":"b"}]}`); err != nil || status != http.StatusTooManyRequests {
		t.Fatalf("second request with default slots: status=%d err=%v", status, err)
	}
	close(gate.release)
	if status := <-first; status != 200 {
		t.Fatalf("first request status = %d", status)
	}
}

func TestUnsupportedParametersRejected(t *testing.T) {
	fake := &fakeAsker{reply: "x"}
	ts := newTest(t, fake, time.Second)
	user := `{"role":"user","content":"hi"}`
	cases := []struct {
		name string
		resp *http.Response
	}{
		{"chat n>1", post(t, ts, testKey, `{"messages":[`+user+`],"n":2}`, nil)},
		{"chat n<0", post(t, ts, testKey, `{"messages":[`+user+`],"n":-1}`, nil)},
		{"chat response_format json", post(t, ts, testKey, `{"messages":[`+user+`],"response_format":{"type":"json_object"}}`, nil)},
		{"chat response_format schema", post(t, ts, testKey, `{"messages":[`+user+`],"response_format":{"type":"json_schema","json_schema":{"name":"x","schema":{}}}}`, nil)},
		{"chat stop string", post(t, ts, testKey, `{"messages":[`+user+`],"stop":"END"}`, nil)},
		{"chat stop array", post(t, ts, testKey, `{"messages":[`+user+`],"stop":["END"]}`, nil)},
		{"chat assistant tool_calls", post(t, ts, testKey, `{"messages":[`+user+`,{"role":"assistant","content":"","tool_calls":[{"id":"c1","type":"function","function":{"name":"f","arguments":"{}"}}]},`+user+`]}`, nil)},
		{"chat assistant function_call", post(t, ts, testKey, `{"messages":[`+user+`,{"role":"assistant","content":"","function_call":{"name":"f","arguments":"{}"}},`+user+`]}`, nil)},
		{"chat trailing assistant", post(t, ts, testKey, `{"messages":[`+user+`,{"role":"assistant","content":"ok"}]}`, nil)},
		{"responses n>1", postResponses(t, ts, testKey, `{"input":"hi","n":2}`, nil)},
		{"responses response_format", postResponses(t, ts, testKey, `{"input":"hi","response_format":{"type":"json_object"}}`, nil)},
		{"responses structured text", postResponses(t, ts, testKey, `{"input":"hi","text":{"format":{"type":"json_schema","json_schema":{"name":"x","schema":{}}}}}`, nil)},
		{"responses assistant tool_calls", postResponses(t, ts, testKey, `{"input":[{"role":"user","content":"hi"},{"role":"assistant","content":"","tool_calls":[{"id":"c1","type":"function","function":{"name":"f","arguments":"{}"}}]},{"role":"user","content":"again"}]}`, nil)},
		{"responses trailing assistant", postResponses(t, ts, testKey, `{"input":[{"role":"user","content":"hi"},{"role":"assistant","content":"ok"}]}`, nil)},
		{"anthropic stop_sequences", anthropicPost(t, ts.URL, testKey, `{"messages":[`+user+`],"stop_sequences":["END"]}`)},
		{"anthropic n>1", anthropicPost(t, ts.URL, testKey, `{"messages":[`+user+`],"n":2}`)},
		{"anthropic assistant tool_calls", anthropicPost(t, ts.URL, testKey, `{"messages":[`+user+`,{"role":"assistant","content":"","tool_calls":[{"id":"c1","type":"function","function":{"name":"f","arguments":"{}"}}]},{"role":"user","content":"again"}]}`)},
		{"anthropic trailing assistant", anthropicPost(t, ts.URL, testKey, `{"messages":[`+user+`,{"role":"assistant","content":"ok"}]}`)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("status = %d body = %s", tc.resp.StatusCode, readBody(t, tc.resp))
			}
			body := chatJSON(t, tc.resp)
			errType, _, msg := errorMessage(body)
			if errType != "invalid_request_error" || !strings.Contains(msg, "not supported") {
				t.Fatalf("error type=%q message=%q, want invalid_request_error mentioning not supported", errType, msg)
			}
		})
	}
	if fake.prompt != "" {
		t.Fatalf("rejected request reached the backend: %q", fake.prompt)
	}
}

func TestUnsupportedParameterDefaultsAccepted(t *testing.T) {
	fake := &fakeAsker{reply: "ok"}
	ts := newTest(t, fake, time.Second)
	cases := []struct {
		name string
		resp *http.Response
	}{
		{"chat null/default", post(t, ts, testKey, `{"messages":[{"role":"user","content":"hi"}],"n":null,"response_format":{"type":"text"},"stop":""}`, nil)},
		{"chat empty stop array", post(t, ts, testKey, `{"messages":[{"role":"user","content":"hi"}],"stop":[]}`, nil)},
		{"chat n=1", post(t, ts, testKey, `{"messages":[{"role":"user","content":"hi"}],"n":1}`, nil)},
		{"chat n=0", post(t, ts, testKey, `{"messages":[{"role":"user","content":"hi"}],"n":0}`, nil)},
		{"responses text default", postResponses(t, ts, testKey, `{"input":"hi","text":{"format":{"type":"text"}},"n":1}`, nil)},
		{"anthropic empty stops", anthropicPost(t, ts.URL, testKey, `{"messages":[{"role":"user","content":"hi"}],"stop_sequences":[],"n":1}`)},
		{"chat trailing system", post(t, ts, testKey, `{"messages":[{"role":"user","content":"hi"},{"role":"system","content":"be brief"}]}`, nil)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d body = %s", tc.resp.StatusCode, readBody(t, tc.resp))
			}
			_ = readBody(t, tc.resp)
		})
	}
}

func TestFlattenOrderingRejectsTrailingNonUser(t *testing.T) {
	if _, err := flatten([]message{
		{Role: "user", Content: json.RawMessage(`"hi"`)},
		{Role: "assistant", Content: json.RawMessage(`"ok"`)},
	}); err == nil || !strings.Contains(err.Error(), "last non-system message") {
		t.Fatalf("trailing assistant error = %v", err)
	}
	got, err := flatten([]message{
		{Role: "user", Content: json.RawMessage(`"hi"`)},
		{Role: "assistant", Content: json.RawMessage(`"ok"`)},
		{Role: "user", Content: json.RawMessage(`"next"`)},
	})
	if err != nil || got != "user: hi\nassistant: ok\nuser: next" {
		t.Fatalf("normal transcript got %q err=%v", got, err)
	}
}
