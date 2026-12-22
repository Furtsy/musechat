package openaiserver

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func getWithKey(t *testing.T, url, key string) *http.Response {
	t.Helper()
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		t.Fatal(err)
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

func TestModelRetrieve(t *testing.T) {
	ts := newTest(t, &fakeAsker{}, 0)
	for _, id := range []string{"muse", "muse-latest", "muse-default", "claude-3-5-sonnet"} {
		resp := getWithKey(t, ts.URL+"/v1/models/"+id, testKey)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("model %q status = %d body = %s", id, resp.StatusCode, readBody(t, resp))
		}
		var body struct {
			ID      string `json:"id"`
			Object  string `json:"object"`
			Created int    `json:"created"`
			OwnedBy string `json:"owned_by"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if body.ID != id || body.Object != "model" || body.Created != 0 || body.OwnedBy != "muse" {
			t.Fatalf("model %q body = %+v", id, body)
		}
	}

	// Path escaping is decoded once by the mux; a safe escaped alias still resolves.
	resp := getWithKey(t, ts.URL+"/v1/models/muse%2Dlatest", testKey)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("escaped model status = %d", resp.StatusCode)
	}
	var escaped struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&escaped); err != nil || escaped.ID != "muse-latest" {
		t.Fatalf("escaped model = %+v err=%v", escaped, err)
	}

	cases := []struct {
		name  string
		path  string
		shape bool
	}{
		{"escaped slash", "/v1/models/muse%2Flatest", true},
		{"escaped space", "/v1/models/%20muse", true},
		{"too long", "/v1/models/" + strings.Repeat("a", maxModelLen+1), true},
		{"trailing slash", "/v1/models/muse/", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp := getWithKey(t, ts.URL+tc.path, testKey)
			if resp.StatusCode != http.StatusNotFound {
				t.Fatalf("status = %d body = %s", resp.StatusCode, readBody(t, resp))
			}
			if !tc.shape {
				return
			}
			var body struct {
				Error struct {
					Type    string `json:"type"`
					Code    string `json:"code"`
					Message string `json:"message"`
				} `json:"error"`
			}
			raw := readBody(t, resp)
			if err := json.Unmarshal([]byte(raw), &body); err != nil || body.Error.Type != "invalid_request_error" || body.Error.Code == "" || body.Error.Message == "" {
				t.Fatalf("error body = %s err=%v", raw, err)
			}
		})
	}

	resp = getWithKey(t, ts.URL+"/v1/models/muse", "")
	if resp.StatusCode != http.StatusUnauthorized || resp.Header.Get("WWW-Authenticate") != "Bearer" {
		t.Fatalf("unauthenticated model status = %d www-auth = %q", resp.StatusCode, resp.Header.Get("WWW-Authenticate"))
	}
	var authBody struct {
		Error struct {
			Type string `json:"type"`
			Code string `json:"code"`
		} `json:"error"`
	}
	raw := readBody(t, resp)
	if err := json.Unmarshal([]byte(raw), &authBody); err != nil || authBody.Error.Code != "invalid_api_key" || authBody.Error.Type != "authentication_error" {
		t.Fatalf("auth body = %s err=%v", raw, err)
	}
}

func TestEndpointAwareErrorEnvelopes(t *testing.T) {
	ts := newTest(t, &fakeAsker{reply: "ok"}, time.Second)
	if resp := getWithKey(t, ts.URL+"/v1/models", ""); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("openai auth status = %d", resp.StatusCode)
	}
	if resp := anthropicPost(t, ts.URL, "", `{"messages":[{"role":"user","content":"hi"}]}`); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anthropic auth status = %d", resp.StatusCode)
	} else {
		var body struct {
			Type  string `json:"type"`
			Error struct {
				Type    string `json:"type"`
				Message string `json:"message"`
				Code    string `json:"code"`
			} `json:"error"`
		}
		raw := readBody(t, resp)
		if err := json.Unmarshal([]byte(raw), &body); err != nil || body.Type != "error" || body.Error.Type != "authentication_error" || body.Error.Message == "" {
			t.Fatalf("anthropic auth body = %s err=%v", raw, err)
		}
	}

	resp := anthropicPost(t, ts.URL, testKey, `{"messages":[{"role":"user","content":"`+strings.Repeat("a", MaxBodyBytes)+`"}]}`)
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("anthropic oversized status = %d", resp.StatusCode)
	}
	if body := decodeAnthropicError(t, resp); body.Type != "error" || body.Error.Type != "request_too_large" {
		t.Fatalf("anthropic oversized error = %+v", body)
	}

	resp = getWithKey(t, ts.URL+"/v1/messages/unknown", testKey)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("anthropic unknown status = %d", resp.StatusCode)
	}
	if body := decodeAnthropicError(t, resp); body.Type != "error" || body.Error.Type != "not_found_error" {
		t.Fatalf("anthropic unknown error = %+v", body)
	}

	resp = getWithKey(t, ts.URL+"/v1/unknown", testKey)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("openai unknown status = %d", resp.StatusCode)
	}
	raw := readBody(t, resp)
	if !strings.Contains(raw, `"invalid_request_error"`) || !strings.Contains(raw, `"not_found"`) {
		t.Fatalf("openai unknown body = %s", raw)
	}
}

func TestWrongMethodUsesJSONEnvelopeAndAuthFirst(t *testing.T) {
	ts := newTest(t, &fakeAsker{reply: "ok"}, time.Second)

	// Unauthenticated wrong-method Anthropic requests are still 401 JSON, not
	// ServeMux's plain-text 405.
	resp := anthropicPathRequest(t, "GET", ts.URL+"/v1/messages", "", "")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET /v1/messages status = %d body = %s", resp.StatusCode, readBody(t, resp))
	}
	if body := decodeAnthropicError(t, resp); body.Type != "error" || body.Error.Type != "authentication_error" {
		t.Fatalf("unauthenticated anthropic wrong-method error = %+v", body)
	}

	// Authenticated wrong method gets 405 with Allow and the Anthropic envelope.
	resp = anthropicPathRequest(t, "GET", ts.URL+"/v1/messages", testKey, "")
	if resp.StatusCode != http.StatusMethodNotAllowed || resp.Header.Get("Allow") != http.MethodPost {
		t.Fatalf("authenticated GET /v1/messages status = %d allow = %q", resp.StatusCode, resp.Header.Get("Allow"))
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/json" {
		t.Fatalf("GET /v1/messages content-type = %q", ct)
	}
	if body := decodeAnthropicError(t, resp); body.Type != "error" || body.Error.Type != "invalid_request_error" || body.Error.Message == "" {
		t.Fatalf("anthropic wrong-method error = %+v", body)
	}

	// One OpenAI route mirrors the same behavior in the OpenAI envelope.
	if resp := getWithKey(t, ts.URL+"/v1/chat/completions", ""); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET /v1/chat/completions status = %d", resp.StatusCode)
	}
	resp = getWithKey(t, ts.URL+"/v1/chat/completions", testKey)
	if resp.StatusCode != http.StatusMethodNotAllowed || resp.Header.Get("Allow") != http.MethodPost {
		t.Fatalf("authenticated GET /v1/chat/completions status = %d allow = %q", resp.StatusCode, resp.Header.Get("Allow"))
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/json" {
		t.Fatalf("GET /v1/chat/completions content-type = %q", ct)
	}
	errType, code, msg := errorMessage(chatJSON(t, resp))
	if errType != "invalid_request_error" || code != "method_not_allowed" || msg == "" {
		t.Fatalf("openai wrong-method error = type %q code %q msg %q", errType, code, msg)
	}

	// Wrong method on a model detail route returns 405 JSON too.
	resp = anthropicPathRequest(t, "POST", ts.URL+"/v1/models/muse", testKey, "")
	if resp.StatusCode != http.StatusMethodNotAllowed || resp.Header.Get("Allow") != http.MethodGet {
		t.Fatalf("POST /v1/models/muse status = %d allow = %q", resp.StatusCode, resp.Header.Get("Allow"))
	}
	if errType, code, _ := errorMessage(chatJSON(t, resp)); errType != "invalid_request_error" || code != "method_not_allowed" {
		t.Fatalf("model wrong-method error = type %q code %q", errType, code)
	}
}

func TestAnthropicGuardErrorsUseAnthropicEnvelope(t *testing.T) {
	h, err := NewHandler(Config{Asker: &fakeAsker{}, APIKey: testKey})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/v1/messages", strings.NewReader(`{"messages":[{"role":"user","content":"hi"}]}`))
	req.Host = "evil.example.com"
	req.Header.Set("X-Api-Key", testKey)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d", rec.Code)
	}
	var body anthropicErrorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.Type != "error" || body.Error.Type != "permission_error" {
		t.Fatalf("body = %s err=%v", rec.Body.String(), err)
	}
}

func TestAnthropicBackendStatusErrorTypes(t *testing.T) {
	cases := map[int]string{
		http.StatusTooManyRequests:     "rate_limit_error",
		529:                            "overloaded_error",
		http.StatusInternalServerError: "api_error",
		http.StatusBadGateway:          "api_error",
	}
	for status, want := range cases {
		t.Run(http.StatusText(status), func(t *testing.T) {
			h, err := NewHandler(Config{
				Asker:  &fakeAsker{err: errors.New("boom")},
				APIKey: testKey,
				Classify: func(error) (int, string) {
					return status, "upstream_error"
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			srv := httptest.NewServer(h)
			t.Cleanup(srv.Close)
			resp := anthropicPost(t, srv.URL, testKey, `{"messages":[{"role":"user","content":"hi"}]}`)
			if resp.StatusCode != status {
				t.Fatalf("status = %d want %d", resp.StatusCode, status)
			}
			if body := decodeAnthropicError(t, resp); body.Type != "error" || body.Error.Type != want {
				t.Fatalf("error type = %q want %q body=%+v", body.Error.Type, want, body)
			}
		})
	}
}

func TestMetricsLabelsNewEndpoints(t *testing.T) {
	ts := newTest(t, &fakeAsker{}, time.Second)
	if resp := getWithKey(t, ts.URL+"/v1/models/muse", testKey); resp.StatusCode != http.StatusOK {
		t.Fatalf("model status = %d", resp.StatusCode)
	}
	if resp := anthropicPathRequest(t, "POST", ts.URL+"/v1/messages/count_tokens", testKey, `{"messages":[{"role":"user","content":"hi"}]}`); resp.StatusCode != http.StatusOK {
		t.Fatalf("count status = %d", resp.StatusCode)
	}
	_, body := getMetrics(t, ts, testKey)
	for _, want := range []string{
		`musechat_http_requests_total{path="/v1/models/{id}",status="200"} 1`,
		`musechat_http_requests_total{path="/v1/messages/count_tokens",status="200"} 1`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("metrics missing %q:\n%s", want, body)
		}
	}
}
