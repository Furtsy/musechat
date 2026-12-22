package openaiserver

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func postResponses(t *testing.T, ts *httptest.Server, key, body string, hdr map[string]string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest("POST", ts.URL+"/v1/responses", strings.NewReader(body))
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

func decodeResponses(t *testing.T, body string) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatalf("response is not JSON: %v\n%s", err, body)
	}
	return out
}

func TestResponsesNonStream(t *testing.T) {
	fake := &fakeAsker{reply: "hello"}
	ts := newTest(t, fake, 0)
	resp := postResponses(t, ts, testKey, `{"model":"muse","input":"hi"}`, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("status %d: %s", resp.StatusCode, readBody(t, resp))
	}
	body := decodeResponses(t, readBody(t, resp))
	if body["object"] != "response" || body["status"] != "completed" {
		t.Fatalf("object/status: %v/%v", body["object"], body["status"])
	}
	id, _ := body["id"].(string)
	if !strings.HasPrefix(id, "resp_") {
		t.Fatalf("id %q", id)
	}
	output, _ := body["output"].([]any)
	item, _ := output[0].(map[string]any)
	content, _ := item["content"].([]any)
	part, _ := content[0].(map[string]any)
	if part["type"] != "output_text" || part["text"] != "hello" {
		t.Fatalf("content part %v", part)
	}
	if fake.prompt != "hi" {
		t.Fatalf("prompt %q", fake.prompt)
	}
	if body["previous_response_id"] != nil {
		t.Fatalf("previous_response_id should be null, got %v", body["previous_response_id"])
	}
	if got := resp.Header.Get(sessionHeader); got != "sess-1" {
		t.Fatalf("%s header %q", sessionHeader, got)
	}
}

func TestResponsesInstructionsAndItems(t *testing.T) {
	fake := &fakeAsker{reply: "ok"}
	ts := newTest(t, fake, 0)
	body := `{"instructions":"be brief","input":[
		{"type":"message","role":"user","content":[{"type":"input_text","text":"first"}]},
		{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ack"}]},
		{"type":"message","role":"user","content":[{"type":"input_text","text":"second"}]}
	]}`
	resp := postResponses(t, ts, testKey, body, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("status %d: %s", resp.StatusCode, readBody(t, resp))
	}
	want := "be brief\nuser: first\nassistant: ack\nuser: second"
	if fake.prompt != want {
		t.Fatalf("prompt %q, want %q", fake.prompt, want)
	}
}

func TestResponsesContinuesPreviousResponse(t *testing.T) {
	fake := &fakeAsker{reply: "hello"}
	ts := newTest(t, fake, 0)
	first := postResponses(t, ts, testKey, `{"input":"hi"}`, nil)
	id, _ := decodeResponses(t, readBody(t, first))["id"].(string)
	second := postResponses(t, ts, testKey, `{"input":"again","previous_response_id":"`+id+`"}`, nil)
	if second.StatusCode != 200 {
		t.Fatalf("status %d: %s", second.StatusCode, readBody(t, second))
	}
	if fake.session != "sess-1" {
		t.Fatalf("session %q", fake.session)
	}
	secondBody := decodeResponses(t, readBody(t, second))
	if secondBody["previous_response_id"] != id {
		t.Fatalf("previous_response_id = %v, want %q", secondBody["previous_response_id"], id)
	}
	unknown := postResponses(t, ts, testKey, `{"input":"x","previous_response_id":"resp_missing"}`, nil)
	if unknown.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown previous_response_id: %d", unknown.StatusCode)
	}
}

func TestResponsesStoreFalse(t *testing.T) {
	fake := &fakeAsker{reply: "hello"}
	ts := newTest(t, fake, 0)
	resp := postResponses(t, ts, testKey, `{"input":"hi","store":false}`, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("status %d: %s", resp.StatusCode, readBody(t, resp))
	}
	body := decodeResponses(t, readBody(t, resp))
	if body["store"] != false {
		t.Fatalf("store = %v, want false", body["store"])
	}
	id, _ := body["id"].(string)
	again := postResponses(t, ts, testKey, `{"input":"again","previous_response_id":"`+id+`"}`, nil)
	if again.StatusCode != http.StatusBadRequest {
		t.Fatalf("un-stored response was continued: %d", again.StatusCode)
	}

	stream := postResponses(t, ts, testKey, `{"input":"hi","stream":true,"store":false}`, nil)
	events := readBody(t, stream)
	if !strings.Contains(events, `"store":false`) || strings.Contains(events, `"store":true`) {
		t.Fatalf("stream store flag not honoured: %s", events)
	}
}

func TestResponsesStreamEvents(t *testing.T) {
	fake := &fakeAsker{deltas: []string{"he", "llo"}, reply: "hello"}
	ts := newTest(t, fake, 0)
	resp := postResponses(t, ts, testKey, `{"input":"hi","stream":true}`, nil)
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("status %d content-type %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	var events []string
	var completed string
	for _, block := range strings.Split(readBody(t, resp), "\n\n") {
		var name, data string
		for _, line := range strings.Split(block, "\n") {
			switch {
			case strings.HasPrefix(line, "event: "):
				name = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				data = strings.TrimPrefix(line, "data: ")
			}
		}
		if name == "" {
			continue
		}
		events = append(events, name)
		var payload map[string]any
		if err := json.Unmarshal([]byte(data), &payload); err != nil {
			t.Fatalf("%s payload is not JSON: %v", name, err)
		}
		if payload["type"] != name {
			t.Fatalf("event %s payload type %v", name, payload["type"])
		}
		if got, _ := payload["sequence_number"].(float64); int(got) != len(events)-1 {
			t.Fatalf("event %s sequence %v", name, payload["sequence_number"])
		}
		if name == "response.completed" {
			completed = data
		}
	}
	want := []string{
		"response.created",
		"response.in_progress",
		"response.output_item.added",
		"response.content_part.added",
		"response.output_text.delta",
		"response.output_text.delta",
		"response.output_text.done",
		"response.content_part.done",
		"response.output_item.done",
		"response.completed",
	}
	if strings.Join(events, ",") != strings.Join(want, ",") {
		t.Fatalf("events:\n got %v\nwant %v", events, want)
	}
	if !strings.Contains(completed, `"text":"hello"`) {
		t.Fatalf("completed event lacks reply: %s", completed)
	}
}

func TestResponsesStreamFailure(t *testing.T) {
	fake := &fakeAsker{err: errors.New("boom")}
	ts := newTest(t, fake, 0)
	resp := postResponses(t, ts, testKey, `{"input":"hi","stream":true}`, nil)
	body := readBody(t, resp)
	if resp.StatusCode != 200 || !strings.Contains(body, "event: response.failed") {
		t.Fatalf("status %d body %s", resp.StatusCode, body)
	}
	if strings.Contains(body, "response.completed") {
		t.Fatalf("failure also completed: %s", body)
	}
}

func TestResponsesBadRequests(t *testing.T) {
	ts := newTest(t, &fakeAsker{}, 0)
	cases := []struct {
		name string
		body string
		key  string
		hdr  map[string]string
	}{
		{"missing input", `{}`, testKey, nil},
		{"empty input", `{"input":[]}`, testKey, nil},
		{"not json", `nope`, testKey, nil},
		{"bad session", `{"input":"x"}`, testKey, map[string]string{"X-Muse-Session": "a b"}},
		{"bad key", `{"input":"x"}`, "wrong", nil},
	}
	for _, tc := range cases {
		resp := postResponses(t, ts, tc.key, tc.body, tc.hdr)
		want := http.StatusBadRequest
		if tc.name == "bad key" {
			want = http.StatusUnauthorized
		}
		if resp.StatusCode != want {
			t.Errorf("%s: status %d, want %d", tc.name, resp.StatusCode, want)
		}
	}
}

func TestContentTextAcceptsResponsesPartTypes(t *testing.T) {
	raw := json.RawMessage(`[{"type":"input_text","text":"a"},{"type":"output_text","text":"b"}]`)
	if got, err := contentText(raw); err != nil || got != "a\nb" {
		t.Fatalf("contentText %q %v", got, err)
	}
	if _, err := contentText(json.RawMessage(`[{"type":"input_text","text":"a"},{"type":"input_image","image_url":"x"}]`)); err == nil || !strings.Contains(err.Error(), "input_image") {
		t.Fatalf("image part error = %v", err)
	}
}
