package openaiserver

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const testKey = "test-key"

type fakeAsker struct {
	prompt  string
	session string
	deltas  []string
	reply   string
	err     error
	block   chan struct{}
}

func (f *fakeAsker) Ask(ctx context.Context, prompt, session string, onDelta func(string)) (string, string, error) {
	f.prompt, f.session = prompt, session
	if f.block != nil {
		select {
		case <-f.block:
		case <-ctx.Done():
			return "", "", ctx.Err()
		}
	}
	for _, d := range f.deltas {
		onDelta(d)
	}
	return f.reply, "sess-1", f.err
}

func newTest(t *testing.T, a Asker, wait time.Duration) *httptest.Server {
	t.Helper()
	h, err := NewHandler(Config{Asker: a, APIKey: testKey, QueueWait: wait})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return ts
}

func post(t *testing.T, ts *httptest.Server, key, body string, hdr map[string]string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest("POST", ts.URL+"/v1/chat/completions", strings.NewReader(body))
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

func readBody(t *testing.T, r *http.Response) string {
	t.Helper()
	b, _ := io.ReadAll(r.Body)
	return string(b)
}

func TestAuthRequired(t *testing.T) {
	ts := newTest(t, &fakeAsker{}, 0)
	for _, key := range []string{"", "wrong", "test-ke"} {
		resp := post(t, ts, key, `{"messages":[{"role":"user","content":"hi"}]}`, nil)
		if resp.StatusCode != 401 {
			t.Fatalf("key %q: status %d", key, resp.StatusCode)
		}
		var body struct {
			Error struct{ Message, Type, Code string }
		}
		if err := json.Unmarshal([]byte(readBody(t, resp)), &body); err != nil || body.Error.Code != "invalid_api_key" || body.Error.Type == "" {
			t.Fatalf("bad error shape: %+v %v", body, err)
		}
	}
	resp, _ := http.Get(ts.URL + "/v1/models")
	if resp.StatusCode != 401 {
		t.Fatalf("models without key: %d", resp.StatusCode)
	}
}

func TestHealthzNeedsNoKeyAndNoCORS(t *testing.T) {
	ts := newTest(t, &fakeAsker{}, 0)
	resp, err := http.Get(ts.URL + "/healthz")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("healthz: %v %v", resp, err)
	}
	if resp.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("CORS header set")
	}
}

func TestModels(t *testing.T) {
	ts := newTest(t, &fakeAsker{}, 0)
	req, _ := http.NewRequest("GET", ts.URL+"/v1/models", nil)
	req.Header.Set("Authorization", "Bearer "+testKey)
	resp, _ := http.DefaultClient.Do(req)
	var body struct {
		Object string
		Data   []struct {
			ID      string
			Object  string
			Created int
			OwnedBy string `json:"owned_by"`
		}
	}
	_ = json.Unmarshal([]byte(readBody(t, resp)), &body)
	if body.Object != "list" || len(body.Data) != 3 {
		t.Fatalf("models: %+v", body)
	}
	ids := make([]string, 0, len(body.Data))
	for _, model := range body.Data {
		ids = append(ids, model.ID)
		if model.Object != "model" || model.OwnedBy != "muse" || model.Created != 0 {
			t.Fatalf("model entry: %+v", model)
		}
	}
	if strings.Join(ids, ",") != "muse,muse-latest,muse-default" {
		t.Fatalf("model ids = %v", ids)
	}
}

func TestNonStream(t *testing.T) {
	fake := &fakeAsker{reply: "hello there"}
	ts := newTest(t, fake, 0)
	resp := post(t, ts, testKey, `{"model":"gpt-4","temperature":0.2,"messages":[{"role":"user","content":"hi"}]}`, map[string]string{"X-Muse-Session": "abc-1"})
	if resp.StatusCode != 200 || resp.Header.Get("X-Muse-Session") != "sess-1" {
		t.Fatalf("status %d hdr %v", resp.StatusCode, resp.Header)
	}
	var body struct {
		Object  string
		Model   string
		Choices []struct {
			Message      struct{ Role, Content string }
			FinishReason string `json:"finish_reason"`
		}
	}
	_ = json.Unmarshal([]byte(readBody(t, resp)), &body)
	if body.Object != "chat.completion" || body.Model != "gpt-4" || body.Choices[0].Message.Content != "hello there" || body.Choices[0].FinishReason != "stop" {
		t.Fatalf("body: %+v", body)
	}
	if fake.prompt != "hi" || fake.session != "abc-1" {
		t.Fatalf("asker got %q %q", fake.prompt, fake.session)
	}
}

func TestStreamChunksAndDone(t *testing.T) {
	fake := &fakeAsker{deltas: []string{"Hel", "lo"}, reply: "Hello world"}
	ts := newTest(t, fake, 0)
	resp := post(t, ts, testKey, `{"stream":true,"messages":[{"role":"user","content":"hi"}]}`, nil)
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content type %q", ct)
	}
	var content strings.Builder
	var events []string
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			continue
		}
		data, ok := strings.CutPrefix(line, "data: ")
		if !ok {
			t.Fatalf("not an SSE data line: %q", line)
		}
		events = append(events, data)
		if data == "[DONE]" {
			continue
		}
		var chunk struct {
			Object  string
			Choices []struct {
				Delta        struct{ Content string }
				FinishReason *string `json:"finish_reason"`
			}
		}
		if err := json.Unmarshal([]byte(data), &chunk); err != nil || chunk.Object != "chat.completion.chunk" {
			t.Fatalf("bad chunk %q: %v", data, err)
		}
		content.WriteString(chunk.Choices[0].Delta.Content)
	}
	if events[len(events)-1] != "[DONE]" || !strings.Contains(events[len(events)-2], `"finish_reason":"stop"`) {
		t.Fatalf("bad ending: %v", events)
	}
	if content.String() != "Hello world" {
		t.Fatalf("content %q (tail must be emitted once, no duplicates)", content.String())
	}
}

func TestStreamFinalOnlyIsOneDelta(t *testing.T) {
	ts := newTest(t, &fakeAsker{reply: "only final"}, 0)
	out := readBody(t, post(t, ts, testKey, `{"stream":true,"messages":[{"role":"user","content":"hi"}]}`, nil))
	if strings.Count(out, `"content":"only final"`) != 1 {
		t.Fatalf("expected one delta: %s", out)
	}
}

func TestStreamReportsRewrittenReply(t *testing.T) {
	ts := newTest(t, &fakeAsker{deltas: []string{"Hello"}, reply: "Goodbye"}, 0)
	body := readBody(t, post(t, ts, testKey, `{"stream":true,"messages":[{"role":"user","content":"hi"}]}`, nil))
	if !strings.Contains(body, `"code":"stream_diverged"`) || strings.Contains(body, `"finish_reason":"stop"`) {
		t.Fatalf("a rewritten reply must not look complete: %s", body)
	}
}

func TestStreamReportsRequestedSession(t *testing.T) {
	ts := newTest(t, &fakeAsker{deltas: []string{"hi"}, reply: "hi"}, 0)
	resp := post(t, ts, testKey, `{"stream":true,"messages":[{"role":"user","content":"hi"}]}`, map[string]string{"X-Muse-Session": "abc-1"})
	_ = readBody(t, resp)
	if got := resp.Header.Get("X-Muse-Session"); got != "abc-1" {
		t.Fatalf("session header = %q", got)
	}
}

func TestStreamReportsCreatedSession(t *testing.T) {
	ts := newTest(t, &fakeAsker{reply: "only final"}, 0)
	resp := post(t, ts, testKey, `{"stream":true,"messages":[{"role":"user","content":"hi"}]}`, nil)
	_ = readBody(t, resp)
	if got := resp.Header.Get("X-Muse-Session"); got != "sess-1" {
		t.Fatalf("created session header = %q", got)
	}
}

func TestStreamFinalChunkCarriesCreatedSession(t *testing.T) {
	ts := newTest(t, &fakeAsker{deltas: []string{"hi"}, reply: "hi"}, 0)
	resp := post(t, ts, testKey, `{"stream":true,"messages":[{"role":"user","content":"hi"}]}`, nil)
	body := readBody(t, resp)
	if resp.Header.Get("X-Muse-Session") != "" {
		t.Fatalf("header was sent before the session was known: %q", resp.Header.Get("X-Muse-Session"))
	}
	if !strings.Contains(body, `"x_muse_session":"sess-1"`) {
		t.Fatalf("final chunk lacks the session id: %s", body)
	}
}

func TestStreamErrorBeforeOutputIsJSON(t *testing.T) {
	ts := newTest(t, &fakeAsker{err: errors.New("boom")}, 0)
	resp := post(t, ts, testKey, `{"stream":true,"messages":[{"role":"user","content":"hi"}]}`, nil)
	if resp.StatusCode != 502 || strings.Contains(readBody(t, resp), "boom") {
		t.Fatalf("status %d (error detail must not leak)", resp.StatusCode)
	}
}

func TestFlatten(t *testing.T) {
	msgs := []message{
		{Role: "user", Content: json.RawMessage(`"first"`)},
		{Role: "system", Content: json.RawMessage(`"be brief"`)},
		{Role: "assistant", Content: json.RawMessage(`[{"type":"text","text":"ok"}]`)},
		{Role: "user", Content: json.RawMessage(`"second"`)},
	}
	got, err := flatten(msgs)
	want := "be brief\nuser: first\nassistant: ok\nuser: second"
	if err != nil || got != want {
		t.Fatalf("got %q err %v", got, err)
	}
	if _, err := flatten([]message{{Role: "system", Content: json.RawMessage(`"x"`)}}); err == nil {
		t.Fatal("no user message must fail")
	}
}

func TestFlattenRejectsNonTextContent(t *testing.T) {
	cases := []struct {
		name string
		msgs []message
		want string
	}{
		{
			name: "image part",
			msgs: []message{{Role: "user", Content: json.RawMessage(`[{"type":"text","text":"look"},{"type":"image_url","image_url":{"url":"x"}}]`)}},
			want: "image_url",
		},
		{
			name: "audio part in system",
			msgs: []message{
				{Role: "system", Content: json.RawMessage(`[{"type":"input_audio","input_audio":{}}]`)},
				{Role: "user", Content: json.RawMessage(`"hi"`)},
			},
			want: "input_audio",
		},
		{
			name: "file part in history",
			msgs: []message{
				{Role: "user", Content: json.RawMessage(`"a"`)},
				{Role: "assistant", Content: json.RawMessage(`[{"type":"file","file":{}}]`)},
				{Role: "user", Content: json.RawMessage(`"b"`)},
			},
			want: "file",
		},
		{
			name: "non-string content",
			msgs: []message{{Role: "user", Content: json.RawMessage(`42`)}},
			want: "string or an array",
		},
		{
			name: "non-string text field",
			msgs: []message{{Role: "user", Content: json.RawMessage(`[{"type":"text","text":7}]`)}},
			want: "string text",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := flatten(tc.msgs)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want mention of %q", err, tc.want)
			}
		})
	}
}

func TestBadRequests(t *testing.T) {
	ts := newTest(t, &fakeAsker{}, 0)
	if r := post(t, ts, testKey, `{"messages":[]}`, nil); r.StatusCode != 400 {
		t.Fatalf("empty messages: %d", r.StatusCode)
	}
	if r := post(t, ts, testKey, `not json`, nil); r.StatusCode != 400 {
		t.Fatalf("bad json: %d", r.StatusCode)
	}
	if r := post(t, ts, testKey, `{"messages":[{"role":"user","content":"x"}]}`, map[string]string{"X-Muse-Session": "a b/../"}); r.StatusCode != 400 {
		t.Fatalf("bad session: %d", r.StatusCode)
	}
}

func TestBodyLimit(t *testing.T) {
	ts := newTest(t, &fakeAsker{}, 0)
	big := `{"messages":[{"role":"user","content":"` + strings.Repeat("a", MaxBodyBytes) + `"}]}`
	if r := post(t, ts, testKey, big, nil); r.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("status %d", r.StatusCode)
	}
}

func TestBusyReturns429(t *testing.T) {
	fake := &fakeAsker{block: make(chan struct{}), reply: "x"}
	ts := newTest(t, fake, 50*time.Millisecond)
	first := make(chan *http.Response, 1)
	go func() { first <- post(t, ts, testKey, `{"messages":[{"role":"user","content":"a"}]}`, nil) }()
	time.Sleep(100 * time.Millisecond)
	resp := post(t, ts, testKey, `{"messages":[{"role":"user","content":"b"}]}`, nil)
	if resp.StatusCode != 429 || resp.Header.Get("Retry-After") == "" {
		t.Fatalf("status %d retry-after %q", resp.StatusCode, resp.Header.Get("Retry-After"))
	}
	close(fake.block)
	if r := <-first; r.StatusCode != 200 {
		t.Fatalf("first request: %d", r.StatusCode)
	}
}

func TestCheckBind(t *testing.T) {
	ok := []string{"127.0.0.1:1", "localhost:1", "[::1]:1"}
	bad := []string{"0.0.0.0:1", ":1", "192.168.1.5:1", "example.com:1", "[::]:1", "noport"}
	for _, a := range ok {
		if err := CheckBind(a, false); err != nil {
			t.Errorf("%s refused: %v", a, err)
		}
	}
	for _, a := range bad {
		if err := CheckBind(a, false); err == nil {
			t.Errorf("%s accepted", a)
		}
	}
	if err := CheckBind("0.0.0.0:1", true); err != nil {
		t.Errorf("insecure override refused: %v", err)
	}
}

func TestKeyAndHandlerGuards(t *testing.T) {
	a, _ := NewKey()
	b, _ := NewKey()
	if len(a) != 48 || a == b {
		t.Fatalf("keys %q %q", a, b)
	}
	if keyMatches("Bearer ", "") || keyMatches("Basic x", "x") {
		t.Fatal("bad key accepted")
	}
	if _, err := NewHandler(Config{Asker: &fakeAsker{}}); err == nil {
		t.Fatal("empty key must be refused")
	}
}

func TestRunShutsDownOnCancel(t *testing.T) {
	h, _ := NewHandler(Config{Asker: &fakeAsker{}, APIKey: testKey})
	ln := newLocalListener(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, ln, h, time.Second) }()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no shutdown")
	}
}
