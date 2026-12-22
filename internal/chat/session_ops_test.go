package chat_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Furtsy/musechat/internal/chat"
	"github.com/Furtsy/musechat/internal/chat/chattest"
	"github.com/Furtsy/musechat/internal/hatch"
	"github.com/Furtsy/musechat/internal/state"
)

type capturedRequest struct {
	method string
	path   string
	body   []byte
}

type requestCapture struct {
	mu       sync.Mutex
	requests []capturedRequest
}

func (c *requestCapture) add(method, path string, body []byte) capturedRequest {
	req := capturedRequest{method: method, path: path, body: append([]byte(nil), body...)}
	c.mu.Lock()
	c.requests = append(c.requests, req)
	c.mu.Unlock()
	return req
}

func (c *requestCapture) all() []capturedRequest {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]capturedRequest(nil), c.requests...)
}

func decodeBody(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("request body %q is not JSON: %v", raw, err)
	}
	return body
}

func TestRenameSessionRequestAndLocalState(t *testing.T) {
	var capture requestCapture
	mock := chattest.Start(t, chattest.Options{Handler: func(method, path string, body []byte) (int, any) {
		capture.add(method, path, body)
		return http.StatusOK, map[string]any{"ok": true}
	}})
	client, st, service := newClient(t, mock, 5*time.Second)
	defer client.Close()
	st.Sessions = []state.Session{{SessionID: "s1", Title: "Old title"}}

	if err := service.RenameSession(" s1 ", "  Release notes  "); err != nil {
		t.Fatalf("RenameSession: %v", err)
	}
	requests := capture.all()
	if len(requests) != 1 {
		t.Fatalf("requests = %d, want 1", len(requests))
	}
	got := requests[0]
	if got.method != "POST" || got.path != "/session/rename" {
		t.Fatalf("request = %s %s, want POST /session/rename", got.method, got.path)
	}
	body := decodeBody(t, got.body)
	if len(body) != 2 || body["session_id"] != "s1" || body["title"] != "Release notes" {
		t.Fatalf("body = %#v, want flat {session_id, title}", body)
	}
	if st.Sessions[0].Title != "Release notes" {
		t.Fatalf("local title = %q", st.Sessions[0].Title)
	}
}

func TestSessionActionsRequestMethodPathBody(t *testing.T) {
	cases := []struct {
		name string
		path string
		call func(*chat.Service, string) error
	}{
		{"pin", "/session/pin", func(s *chat.Service, id string) error { return s.PinSession(id) }},
		{"unpin", "/session/unpin", func(s *chat.Service, id string) error { return s.UnpinSession(id) }},
		{"archive", "/session/archive", func(s *chat.Service, id string) error { return s.ArchiveSession(id) }},
		{"unarchive", "/session/unarchive", func(s *chat.Service, id string) error { return s.UnarchiveSession(id) }},
		{"delete", "/session/delete", func(s *chat.Service, id string) error { return s.DeleteSession(id) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var capture requestCapture
			mock := chattest.Start(t, chattest.Options{Handler: func(method, path string, body []byte) (int, any) {
				capture.add(method, path, body)
				return http.StatusOK, map[string]any{"ok": true}
			}})
			client, st, service := newClient(t, mock, 5*time.Second)
			defer client.Close()
			st.Sessions = []state.Session{{SessionID: "s1", Title: "Keep"}}
			st.CurrentSession = "s1"

			if err := tc.call(service, " s1 "); err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
			requests := capture.all()
			if len(requests) != 1 {
				t.Fatalf("requests = %d, want 1", len(requests))
			}
			got := requests[0]
			if got.method != "POST" || got.path != tc.path {
				t.Fatalf("request = %s %s, want POST %s", got.method, got.path, tc.path)
			}
			body := decodeBody(t, got.body)
			if len(body) != 2 || body["session_id"] != "s1" || body["method"] != "/api"+tc.path {
				t.Fatalf("body = %#v, want {method: /api%s, session_id: s1}", body, tc.path)
			}
			if tc.name == "delete" {
				if len(st.Sessions) != 0 || st.CurrentSession != "" {
					t.Fatalf("delete left local state: sessions=%v current=%q", st.Sessions, st.CurrentSession)
				}
				if len(st.DeletedSessions) != 1 || st.DeletedSessions[0] != "s1" {
					t.Fatalf("delete did not tombstone the chat: %v", st.DeletedSessions)
				}
			}
		})
	}
}

func TestSessionActionsValidateInputsLocally(t *testing.T) {
	var capture requestCapture
	mock := chattest.Start(t, chattest.Options{Handler: func(method, path string, body []byte) (int, any) {
		capture.add(method, path, body)
		return http.StatusOK, map[string]any{"ok": true}
	}})
	client, _, service := newClient(t, mock, 5*time.Second)
	defer client.Close()

	cases := []struct {
		name string
		err  error
		want string
	}{
		{"rename empty id", service.RenameSession("  ", "Title"), "session id"},
		{"rename empty title", service.RenameSession("s1", "  "), "title"},
		{"pin empty id", service.PinSession(""), "session id"},
		{"unpin empty id", service.UnpinSession(""), "session id"},
		{"archive empty id", service.ArchiveSession(""), "session id"},
		{"unarchive empty id", service.UnarchiveSession(""), "session id"},
		{"delete empty id", service.DeleteSession(""), "session id"},
		{"search empty query", func() error { _, err := service.SearchChats("  ", 0, ""); return err }(), "query"},
		{"search negative limit", func() error { _, err := service.SearchChats("x", -1, ""); return err }(), "limit"},
	}
	for _, tc := range cases {
		if tc.err == nil || !strings.Contains(tc.err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want error containing %q", tc.name, tc.err, tc.want)
		}
	}
	if got := len(capture.all()); got != 0 {
		t.Fatalf("validation failures sent %d requests", got)
	}
}

func TestSessionActionContextAndErrors(t *testing.T) {
	status := http.StatusOK
	reply := any(map[string]any{"ok": true})
	var capture requestCapture
	mock := chattest.Start(t, chattest.Options{Handler: func(method, path string, body []byte) (int, any) {
		capture.add(method, path, body)
		return status, reply
	}})
	client, st, service := newClient(t, mock, 5*time.Second)
	defer client.Close()
	st.Sessions = []state.Session{{SessionID: "s1", Title: "Keep"}}

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := service.RenameSessionContext(canceled, "s1", "Title"); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled rename err = %v, want context.Canceled", err)
	}
	if got := len(capture.all()); got != 0 {
		t.Fatalf("cancelled request reached server (%d)", got)
	}

	status = http.StatusBadRequest
	reply = map[string]any{"error": "bad session"}
	err := service.PinSession("s1")
	var httpErr *hatch.HTTPError
	if !errors.As(err, &httpErr) || httpErr.Status != http.StatusBadRequest {
		t.Fatalf("HTTP error = %v, want *hatch.HTTPError 400", err)
	}

	status = http.StatusOK
	reply = map[string]any{"ok": false, "error": "delete refused"}
	if err := service.DeleteSession("s1"); err == nil || !strings.Contains(err.Error(), "delete refused") {
		t.Fatalf("delete ok:false err = %v", err)
	}
	if len(st.Sessions) != 1 || st.Sessions[0].SessionID != "s1" {
		t.Fatalf("failed delete changed local state: %+v", st.Sessions)
	}
}

func TestSearchChatsRequestAndResponseParsing(t *testing.T) {
	var capture requestCapture
	mock := chattest.Start(t, chattest.Options{Handler: func(method, path string, body []byte) (int, any) {
		capture.add(method, path, body)
		return http.StatusOK, map[string]any{
			"result": map[string]any{
				"hits": []any{
					map[string]any{
						"chat_event": map[string]any{
							"id":         "ev-1",
							"event_name": "message.assistant",
							"payload": map[string]any{
								"role":         "assistant",
								"message_id":   "m-1",
								"display_text": "Hello Lisbon",
							},
						},
						"session": map[string]any{"session_id": "s-1", "title": "Trip"},
						"snippet": " ... Lisbon ... ",
					},
					map[string]any{
						"session_id": "s-2",
						"title":      "Second",
						"message_id": "m-2",
						"snippet":    "other",
						"text":       "Other body",
					},
				},
				"has_more": true,
			},
		}
	}})
	client, _, service := newClient(t, mock, 5*time.Second)
	defer client.Close()

	result, err := service.SearchChats("holiday plans & more", 5, "s 1")
	if err != nil {
		t.Fatalf("SearchChats: %v", err)
	}
	requests := capture.all()
	if len(requests) != 1 {
		t.Fatalf("requests = %d, want 1", len(requests))
	}
	got := requests[0]
	if got.method != "GET" || len(got.body) != 0 {
		t.Fatalf("request = %s body=%q", got.method, got.body)
	}
	parsed, err := url.Parse(got.path)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Path != "/chat/search" {
		t.Fatalf("path = %q", parsed.Path)
	}
	query := parsed.Query()
	if query.Get("query") != "holiday plans & more" || query.Get("limit") != "5" || query.Get("session_id") != "s 1" {
		t.Fatalf("query = %#v (raw path %q)", query, got.path)
	}
	if !result.HasMore || len(result.Hits) != 2 {
		t.Fatalf("result = %+v", result)
	}
	first := result.Hits[0]
	if first.SessionID != "s-1" || first.Title != "Trip" || first.MessageID != "m-1" || first.EventID != "ev-1" || first.Role != "assistant" || first.Snippet != " ... Lisbon ... " || first.Text != "Hello Lisbon" {
		t.Fatalf("first hit = %+v", first)
	}
	second := result.Hits[1]
	if second.SessionID != "s-2" || second.Title != "Second" || second.MessageID != "m-2" || second.Snippet != "other" {
		t.Fatalf("second hit = %+v", second)
	}
}

func TestSearchChatsAcceptsFlatRootAndOmitsEmptyFilters(t *testing.T) {
	var capture requestCapture
	mock := chattest.Start(t, chattest.Options{Handler: func(method, path string, body []byte) (int, any) {
		capture.add(method, path, body)
		return http.StatusOK, map[string]any{
			"hits": []any{map[string]any{
				"chat_event": map[string]any{"message_id": "m-9", "text": "katsu"},
				"snippet":    "katsu",
			}},
			"has_more": "false",
		}
	}})
	client, _, service := newClient(t, mock, 5*time.Second)
	defer client.Close()

	result, err := service.SearchChats("katsu", 0, "")
	if err != nil {
		t.Fatalf("SearchChats: %v", err)
	}
	requests := capture.all()
	if len(requests) != 1 {
		t.Fatalf("requests = %d", len(requests))
	}
	parsed, err := url.Parse(requests[0].path)
	if err != nil {
		t.Fatal(err)
	}
	query := parsed.Query()
	if query.Get("query") != "katsu" || query.Has("limit") || query.Has("session_id") {
		t.Fatalf("query = %#v (raw %q)", query, requests[0].path)
	}
	if result.HasMore || len(result.Hits) != 1 || result.Hits[0].MessageID != "m-9" || result.Hits[0].Text != "katsu" {
		t.Fatalf("result = %+v", result)
	}
}

func TestRenameSessionSanitisesTitle(t *testing.T) {
	var capture requestCapture
	mock := chattest.Start(t, chattest.Options{Handler: func(method, path string, body []byte) (int, any) {
		capture.add(method, path, body)
		return http.StatusOK, map[string]any{"ok": true}
	}})
	client, st, service := newClient(t, mock, 5*time.Second)
	defer client.Close()
	st.Sessions = []state.Session{{SessionID: "s1", Title: "Old"}}

	if err := service.RenameSession("s1", "  Release\n\tnotes \x1b "); err != nil {
		t.Fatalf("RenameSession: %v", err)
	}
	requests := capture.all()
	if len(requests) != 1 {
		t.Fatalf("requests = %d, want 1", len(requests))
	}
	body := decodeBody(t, requests[0].body)
	if body["title"] != "Release notes" {
		t.Fatalf("title = %#v, want sanitised one-line title", body["title"])
	}
	if st.Sessions[0].Title != "Release notes" {
		t.Fatalf("local title = %q", st.Sessions[0].Title)
	}
}

func TestDeleteSessionRequiresPositiveConfirmation(t *testing.T) {
	cases := []struct {
		name    string
		reply   any
		wantErr bool
	}{
		{"empty 2xx", map[string]any{}, true},
		{"explicit error only", map[string]any{"error": "nope"}, true},
		{"nested error", map[string]any{"result": map[string]any{"error": "nope"}}, true},
		{"explicit ok false", map[string]any{"ok": false, "error": "refused"}, true},
		{"ok true", map[string]any{"ok": true}, false},
		{"result ok true", map[string]any{"result": map[string]any{"ok": true}}, false},
		{"non-error result", map[string]any{"result": map[string]any{"deleted": true}}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mock := chattest.Start(t, chattest.Options{Handler: func(method, path string, body []byte) (int, any) {
				return http.StatusOK, tc.reply
			}})
			client, st, service := newClient(t, mock, 5*time.Second)
			defer client.Close()
			st.Sessions = []state.Session{{SessionID: "s1", Title: "Keep"}}
			st.CurrentSession = "s1"

			err := service.DeleteSession("s1")
			if tc.wantErr {
				if err == nil {
					t.Fatal("ambiguous delete response was reported as success")
				}
				if len(st.Sessions) != 1 || st.CurrentSession != "s1" || len(st.DeletedSessions) != 0 {
					t.Fatalf("failed delete changed local state: %+v current=%q tombstones=%v", st.Sessions, st.CurrentSession, st.DeletedSessions)
				}
				return
			}
			if err != nil {
				t.Fatalf("confirmed delete: %v", err)
			}
			if len(st.Sessions) != 0 || st.CurrentSession != "" || len(st.DeletedSessions) != 1 {
				t.Fatalf("confirmed delete did not update local state: %+v current=%q tombstones=%v", st.Sessions, st.CurrentSession, st.DeletedSessions)
			}
		})
	}
}

func TestListSessionsStrictFailsInsteadOfLocalFallback(t *testing.T) {
	mock := chattest.Start(t, chattest.Options{SessionsStatus: http.StatusUnauthorized})
	client, st, service := newClient(t, mock, 5*time.Second)
	defer client.Close()
	st.Sessions = []state.Session{{SessionID: "local-1", Title: "Local"}}

	if _, err := service.ListSessionsStrict(); err == nil || !hatch.IsAuth(err) {
		t.Fatalf("strict list err = %v, want authentication error", err)
	}
	// The read-only list keeps the offline local fallback.
	list, err := service.ListSessions()
	if err != nil || len(list) != 1 || list[0].SessionID != "local-1" {
		t.Fatalf("ordinary list = %+v err=%v, want local fallback", list, err)
	}
}

func TestSearchChatsRoleFallsBackToEventNameAndFlatRole(t *testing.T) {
	mock := chattest.Start(t, chattest.Options{Handler: func(method, path string, body []byte) (int, any) {
		return http.StatusOK, map[string]any{
			"hits": []any{
				map[string]any{
					"session_id": "s1",
					"chat_event": map[string]any{
						"id":         "e1",
						"event_name": "message.assistant",
						"payload":    map[string]any{"display_text": "derived role"},
					},
				},
				map[string]any{
					"session_id": "s2",
					"role":       "user",
					"event_name": "message.user",
					"text":       "flat role",
				},
			},
		}
	}})
	client, _, service := newClient(t, mock, 5*time.Second)
	defer client.Close()

	result, err := service.SearchChats("role", 5, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Hits) != 2 {
		t.Fatalf("hits = %+v", result.Hits)
	}
	if result.Hits[0].Role != "assistant" || result.Hits[0].Text != "derived role" {
		t.Fatalf("event_name fallback hit = %+v", result.Hits[0])
	}
	if result.Hits[1].Role != "user" || result.Hits[1].Text != "flat role" {
		t.Fatalf("flat role hit = %+v", result.Hits[1])
	}
}

func TestSearchChatsEmptyResultIsNotNil(t *testing.T) {
	mock := chattest.Start(t, chattest.Options{Handler: func(method, path string, body []byte) (int, any) {
		return http.StatusOK, map[string]any{"hits": []any{}, "has_more": false}
	}})
	client, _, service := newClient(t, mock, 5*time.Second)
	defer client.Close()
	result, err := service.SearchChats("none", 0, "")
	if err != nil {
		t.Fatal(err)
	}
	if result.Hits == nil || len(result.Hits) != 0 || result.HasMore {
		t.Fatalf("result = %+v", result)
	}
}
