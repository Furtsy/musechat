package cli

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Furtsy/musechat/internal/chat"
	"github.com/Furtsy/musechat/internal/chat/chattest"
	"github.com/Furtsy/musechat/internal/hatch"
	"github.com/Furtsy/musechat/internal/httpx"
	"github.com/Furtsy/musechat/internal/state"
)

type cliCapturedRequest struct {
	method string
	path   string
	body   []byte
}

type cliCapture struct {
	mu       sync.Mutex
	requests []cliCapturedRequest
}

func (c *cliCapture) add(method, path string, body []byte) {
	c.mu.Lock()
	c.requests = append(c.requests, cliCapturedRequest{method: method, path: path, body: append([]byte(nil), body...)})
	c.mu.Unlock()
}

func (c *cliCapture) all() []cliCapturedRequest {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]cliCapturedRequest(nil), c.requests...)
}

func stubSessionConnection(t *testing.T, service *chat.Service) {
	t.Helper()
	old := withSessionConnection
	withSessionConnection = func(_ *state.State, _ flags, _ func(string, string), fn func(*hatch.Client, *chat.Service) error) error {
		return fn(nil, service)
	}
	t.Cleanup(func() { withSessionConnection = old })
}

func decodeCLIBody(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("body %q is not JSON: %v", raw, err)
	}
	return body
}

func TestRemoteSearchCommandHumanAndJSON(t *testing.T) {
	var capture cliCapture
	_, service := newMockService(t, chattest.Options{
		Sessions: mockSessions(),
		Handler: func(method, path string, body []byte) (int, any) {
			capture.add(method, path, body)
			return http.StatusOK, map[string]any{
				"result": map[string]any{
					"hits": []any{map[string]any{
						"chat_event": map[string]any{
							"id": "ev-1",
							"payload": map[string]any{
								"role":         "assistant",
								"message_id":   "m-1",
								"display_text": "Lisbon in spring",
							},
						},
						"session": map[string]any{"session_id": "s-1", "title": "Holiday"},
						"snippet": "Lisbon in spring",
					}},
					"has_more": true,
				},
			}
		},
	})
	stubSessionConnection(t, service)

	humanFlags := flags{
		values: map[string]string{"limit": "5", "session": "s-1"},
		bools:  map[string]bool{"remote": true},
	}
	var err error
	out := captureStdout(t, func() {
		err = searchCommand(humanFlags, []string{"holiday", "plans"}, makePainter(false))
	})
	if err != nil {
		t.Fatalf("human remote search: %v", err)
	}
	for _, want := range []string{"Holiday", "s-1", "m-1", "assistant", "Lisbon in spring", "more matches"} {
		if !strings.Contains(out, want) {
			t.Errorf("human output is missing %q:\n%s", want, out)
		}
	}
	requests := capture.all()
	if len(requests) != 1 {
		t.Fatalf("requests = %d, want 1", len(requests))
	}
	if requests[0].method != "GET" || len(requests[0].body) != 0 {
		t.Fatalf("request = %s body=%q", requests[0].method, requests[0].body)
	}
	parsed, parseErr := url.Parse(requests[0].path)
	if parseErr != nil {
		t.Fatal(parseErr)
	}
	query := parsed.Query()
	if parsed.Path != "/chat/search" || query.Get("query") != "holiday plans" || query.Get("limit") != "5" || query.Get("session_id") != "s-1" {
		t.Fatalf("path = %q, query = %#v", requests[0].path, query)
	}

	jsonFlags := flags{
		values: map[string]string{"limit": "3", "chat": "s-old"},
		bools:  map[string]bool{"remote": true, "json": true},
	}
	out = captureStdout(t, func() {
		err = searchCommand(jsonFlags, []string{"lisbon"}, makePainter(false))
	})
	if err != nil {
		t.Fatalf("json remote search: %v", err)
	}
	var result chat.SearchResult
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		t.Fatalf("json output %q: %v", out, err)
	}
	if !result.HasMore || len(result.Hits) != 1 || result.Hits[0].SessionID != "s-1" || result.Hits[0].Title != "Holiday" || result.Hits[0].MessageID != "m-1" {
		t.Fatalf("json result = %+v", result)
	}
	requests = capture.all()
	if len(requests) != 2 {
		t.Fatalf("requests = %d, want 2", len(requests))
	}
	parsed, parseErr = url.Parse(requests[1].path)
	if parseErr != nil {
		t.Fatal(parseErr)
	}
	query = parsed.Query()
	if query.Get("query") != "lisbon" || query.Get("limit") != "3" || query.Get("session_id") != "s-old" {
		t.Fatalf("chat alias query = %#v (path %q)", query, requests[1].path)
	}
}

func TestRemoteSearchRefusesWhenNotLoggedIn(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	f := flags{values: map[string]string{}, bools: map[string]bool{"remote": true}}
	err := searchCommand(f, []string{"hello"}, makePainter(false))
	if err == nil || !strings.Contains(err.Error(), "not logged in") {
		t.Fatalf("err = %v, want not logged in", err)
	}
}

func TestLocalSearchStillSearchesExportsWithoutConnection(t *testing.T) {
	dir := t.TempDir()
	writeDoc(t, dir, "chat.md", "2026-01-01T00:00:00Z", "kubernetes deploy notes\n")
	f := flags{values: map[string]string{"dir": dir, "limit": "5"}, bools: map[string]bool{}}
	var err error
	out := captureStdout(t, func() {
		err = searchCommand(f, []string{"kubernetes"}, makePainter(false))
	})
	if err != nil {
		t.Fatalf("local search: %v", err)
	}
	if !strings.Contains(out, "chat.md") {
		t.Fatalf("local search output = %q", out)
	}
}

func TestRenamePinArchiveCommandsUseMockGateway(t *testing.T) {
	var capture cliCapture
	st, service := newMockService(t, chattest.Options{
		Sessions: mockSessions(),
		Handler: func(method, path string, body []byte) (int, any) {
			capture.add(method, path, body)
			return http.StatusOK, map[string]any{"ok": true}
		},
	})
	stubSessionConnection(t, service)

	var err error
	out := captureStdout(t, func() {
		err = renameCommand(st, flags{values: map[string]string{}, bools: map[string]bool{}},
			[]string{"s-o", "Release", "notes"}, makePainter(false), func(string, string) {})
	})
	if err != nil {
		t.Fatalf("rename: %v", err)
	}
	if !strings.Contains(out, "Renamed") || !strings.Contains(out, "Release notes") {
		t.Fatalf("rename output = %q", out)
	}
	requests := capture.all()
	if len(requests) != 1 {
		t.Fatalf("requests = %d, want 1", len(requests))
	}
	if requests[0].method != "POST" || requests[0].path != "/session/rename" {
		t.Fatalf("rename request = %s %s", requests[0].method, requests[0].path)
	}
	body := decodeCLIBody(t, requests[0].body)
	if len(body) != 2 || body["session_id"] != "s-old" || body["title"] != "Release notes" {
		t.Fatalf("rename body = %#v", body)
	}

	out = captureStdout(t, func() {
		err = pinCommand(st, flags{values: map[string]string{}, bools: map[string]bool{}},
			[]string{"1"}, makePainter(false), func(string, string) {})
	})
	if err != nil {
		t.Fatalf("pin: %v", err)
	}
	if !strings.Contains(out, "Pinned chat s-new") {
		t.Fatalf("pin output = %q", out)
	}
	requests = capture.all()
	if len(requests) != 2 || requests[1].path != "/session/pin" {
		t.Fatalf("pin request = %+v", requests[len(requests)-1])
	}
	body = decodeCLIBody(t, requests[1].body)
	if len(body) != 2 || body["session_id"] != "s-new" || body["method"] != "/api/session/pin" {
		t.Fatalf("pin body = %#v", body)
	}

	jsonFlags := flags{values: map[string]string{}, bools: map[string]bool{"json": true}}
	out = captureStdout(t, func() {
		err = archiveCommand(st, jsonFlags, []string{"s-old"}, makePainter(false), func(string, string) {})
	})
	if err != nil {
		t.Fatalf("archive: %v", err)
	}
	var jsonOut map[string]any
	if err := json.Unmarshal([]byte(out), &jsonOut); err != nil {
		t.Fatalf("archive json %q: %v", out, err)
	}
	if jsonOut["ok"] != true || jsonOut["session_id"] != "s-old" {
		t.Fatalf("archive json = %#v", jsonOut)
	}
	requests = capture.all()
	if len(requests) != 3 || requests[2].path != "/session/archive" {
		t.Fatalf("archive request = %+v", requests[len(requests)-1])
	}

	for _, tc := range []struct {
		name string
		path string
		call func(*state.State) error
	}{
		{"unpin", "/session/unpin", func(s *state.State) error {
			return unpinCommand(s, flags{values: map[string]string{}, bools: map[string]bool{}}, []string{"s-old"}, makePainter(false), func(string, string) {})
		}},
		{"unarchive", "/session/unarchive", func(s *state.State) error {
			return unarchiveCommand(s, flags{values: map[string]string{}, bools: map[string]bool{}}, []string{"s-old"}, makePainter(false), func(string, string) {})
		}},
	} {
		if err := tc.call(st); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		requests = capture.all()
		last := requests[len(requests)-1]
		if last.path != tc.path || last.method != "POST" {
			t.Fatalf("%s request = %s %s, want POST %s", tc.name, last.method, last.path, tc.path)
		}
		body := decodeCLIBody(t, last.body)
		if len(body) != 2 || body["session_id"] != "s-old" || body["method"] != "/api"+tc.path {
			t.Fatalf("%s body = %#v", tc.name, body)
		}
	}
}

func TestSessionTargetResolutionErrors(t *testing.T) {
	var capture cliCapture
	st, service := newMockService(t, chattest.Options{
		Sessions: []any{
			map[string]any{"session_id": "chat-aaa", "title": "A", "updated_at": "2026-02-01T00:00:00Z"},
			map[string]any{"session_id": "chat-aab", "title": "B", "updated_at": "2026-01-01T00:00:00Z"},
		},
		Handler: func(method, path string, body []byte) (int, any) {
			capture.add(method, path, body)
			return http.StatusOK, map[string]any{"ok": true}
		},
	})
	stubSessionConnection(t, service)
	painter := makePainter(false)
	logf := func(string, string) {}

	for target, want := range map[string]string{
		"chat-aa": "ambiguous",
		"missing": "no chat found",
		"9":       "out of range",
	} {
		err := pinCommand(st, flags{values: map[string]string{}, bools: map[string]bool{}}, []string{target}, painter, logf)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("target %q: err = %v, want %q", target, err, want)
		}
	}
	if got := len(capture.all()); got != 0 {
		t.Fatalf("failed resolution sent %d requests", got)
	}

	err := pinCommand(st, flags{values: map[string]string{}, bools: map[string]bool{}}, nil, painter, logf)
	if err == nil {
		t.Fatal("pin without a target succeeded")
	}
	if code, _ := classify(err); code != exitUsage {
		t.Fatalf("pin usage err = %v (code %d)", err, code)
	}
}

func TestDeleteConfirmationAndYes(t *testing.T) {
	var capture cliCapture
	st, service := newMockService(t, chattest.Options{
		Sessions: mockSessions(),
		Handler: func(method, path string, body []byte) (int, any) {
			capture.add(method, path, body)
			return http.StatusOK, map[string]any{"ok": true}
		},
	})
	stubSessionConnection(t, service)
	st.Sessions = []state.Session{{SessionID: "s-old", Title: "Old chat"}}
	st.CurrentSession = "s-old"

	savedTTY := commandStdinIsTTY
	savedReader := stdinReader
	t.Cleanup(func() {
		commandStdinIsTTY = savedTTY
		stdinReader = savedReader
	})
	commandStdinIsTTY = func() bool { return false }

	err := deleteCommand(st, flags{values: map[string]string{}, bools: map[string]bool{}}, []string{"s-old"}, makePainter(false), func(string, string) {})
	if err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("non-interactive delete err = %v", err)
	}
	if code, _ := classify(err); code != exitUsage {
		t.Fatalf("non-interactive delete code = %d", code)
	}
	if got := len(capture.all()); got != 0 {
		t.Fatalf("unconfirmed delete sent %d requests", got)
	}

	commandStdinIsTTY = func() bool { return true }
	jsonErr := deleteCommand(st, flags{values: map[string]string{}, bools: map[string]bool{"json": true}}, []string{"s-old"}, makePainter(false), func(string, string) {})
	if jsonErr == nil || !strings.Contains(jsonErr.Error(), "--yes") {
		t.Fatalf("json delete without --yes err = %v", jsonErr)
	}
	if got := len(capture.all()); got != 0 {
		t.Fatalf("json unconfirmed delete sent %d requests", got)
	}

	for _, answer := range []string{"n\n", "\n"} {
		stdinReader = newLineReader(answer)
		_ = captureStderr(t, func() {
			err = deleteCommand(st, flags{values: map[string]string{}, bools: map[string]bool{}}, []string{"s-old"}, makePainter(false), func(string, string) {})
		})
		if err == nil || !strings.Contains(err.Error(), "cancelled") {
			t.Fatalf("answer %q: err = %v", answer, err)
		}
		if got := len(capture.all()); got != 0 {
			t.Fatalf("answer %q sent %d requests", answer, got)
		}
	}
	if len(st.Sessions) != 1 || st.CurrentSession != "s-old" {
		t.Fatalf("cancelled delete changed state: sessions=%v current=%q", st.Sessions, st.CurrentSession)
	}

	stdinReader = newLineReader("y\n")
	var out string
	_ = captureStderr(t, func() {
		out = captureStdout(t, func() {
			err = deleteCommand(st, flags{values: map[string]string{}, bools: map[string]bool{}}, []string{"s-old"}, makePainter(false), func(string, string) {})
		})
	})
	if err != nil {
		t.Fatalf("confirmed delete: %v", err)
	}
	if !strings.Contains(out, "Deleted chat s-old") {
		t.Fatalf("delete output = %q", out)
	}
	requests := capture.all()
	if len(requests) != 1 || requests[0].method != "POST" || requests[0].path != "/session/delete" {
		t.Fatalf("delete request = %+v", requests)
	}
	body := decodeCLIBody(t, requests[0].body)
	if len(body) != 2 || body["session_id"] != "s-old" || body["method"] != "/api/session/delete" {
		t.Fatalf("delete body = %#v", body)
	}
	if len(st.Sessions) != 0 || st.CurrentSession != "" {
		t.Fatalf("deleted chat left local state: sessions=%v current=%q", st.Sessions, st.CurrentSession)
	}

	commandStdinIsTTY = func() bool { return false }
	yesFlags := flags{values: map[string]string{}, bools: map[string]bool{"yes": true}}
	out = captureStdout(t, func() {
		err = deleteCommand(st, yesFlags, []string{"s-new"}, makePainter(false), func(string, string) {})
	})
	if err != nil {
		t.Fatalf("--yes delete: %v", err)
	}
	if !strings.Contains(out, "Deleted chat s-new") {
		t.Fatalf("--yes delete output = %q", out)
	}
	requests = capture.all()
	if len(requests) != 2 || requests[1].path != "/session/delete" {
		t.Fatalf("--yes delete request = %+v", requests)
	}
	body = decodeCLIBody(t, requests[1].body)
	if len(body) != 2 || body["session_id"] != "s-new" || body["method"] != "/api/session/delete" {
		t.Fatalf("--yes delete body = %#v", body)
	}
}

func TestSessionCommandUsageThroughRun(t *testing.T) {
	cases := []struct {
		argv      []string
		wantError string
	}{
		{[]string{"rename"}, "usage: musechat rename"},
		{[]string{"rename", "s1"}, "usage: musechat rename"},
		{[]string{"pin"}, "usage: musechat pin"},
		{[]string{"pin", "s-old", "extra"}, "usage: musechat pin"},
		{[]string{"unarchive", "s-old", "extra"}, "usage: musechat unarchive"},
		{[]string{"delete"}, "usage: musechat delete"},
		{[]string{"delete", "s-old", "extra", "--yes"}, "usage: musechat delete"},
		{[]string{"delete", "s1"}, "--yes"},
		{[]string{"delete", "1", "--yes"}, "exact session id"},
		{[]string{"search", "--remote"}, "usage: musechat search --remote"},
		{[]string{"search", "--remote", "hello", "--limit", "0"}, "--limit"},
	}
	for _, tc := range cases {
		code, _, errOut := runIn(t, tc.argv...)
		if code != exitUsage || !strings.Contains(errOut, tc.wantError) {
			t.Errorf("%v: code=%d stderr=%q, want usage error with %q", tc.argv, code, errOut, tc.wantError)
		}
	}
}

func TestHelpMentionsRemoteChatManagement(t *testing.T) {
	text := helpText(makePainter(false))
	for _, want := range []string{
		"rename <chat> <title>", "pin <chat>", "unpin <chat>", "archive <chat>", "unarchive <chat>", "delete <chat>",
		"search --remote",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("help is missing %q", want)
		}
	}
}

func TestSessionOperationsAllowDirectValidSessionID(t *testing.T) {
	var capture cliCapture
	st, service := newMockService(t, chattest.Options{
		Sessions: mockSessions(),
		Handler: func(method, path string, body []byte) (int, any) {
			capture.add(method, path, body)
			return http.StatusOK, map[string]any{"ok": true}
		},
	})
	stubSessionConnection(t, service)
	painter := makePainter(false)
	logf := func(string, string) {}

	var err error
	out := captureStdout(t, func() {
		err = unarchiveCommand(st, flags{values: map[string]string{}, bools: map[string]bool{}},
			[]string{"s-archived"}, painter, logf)
	})
	if err != nil {
		t.Fatalf("unarchive archived chat by id: %v", err)
	}
	if !strings.Contains(out, "Unarchived chat s-archived") {
		t.Fatalf("unarchive output = %q", out)
	}
	requests := capture.all()
	if len(requests) != 1 || requests[0].path != "/session/unarchive" {
		t.Fatalf("unarchive requests = %+v", requests)
	}
	body := decodeCLIBody(t, requests[0].body)
	if body["session_id"] != "s-archived" || body["method"] != "/api/session/unarchive" {
		t.Fatalf("unarchive body = %#v", body)
	}

	err = pinCommand(st, flags{values: map[string]string{}, bools: map[string]bool{}},
		[]string{"missing"}, painter, logf)
	if err == nil || !strings.Contains(err.Error(), "no chat found") {
		t.Fatalf("plain word target err = %v, want no chat found", err)
	}
	if got := len(capture.all()); got != 1 {
		t.Fatalf("invalid target sent a request (%d total)", got)
	}
}

func TestSessionOperationFailsOnRemoteListError(t *testing.T) {
	st, service := newMockService(t, chattest.Options{
		Sessions:       mockSessions(),
		SessionsStatus: http.StatusUnauthorized,
	})
	st.Sessions = []state.Session{{SessionID: "s-old", Title: "Local fallback"}}
	stubSessionConnection(t, service)

	err := pinCommand(st, flags{values: map[string]string{}, bools: map[string]bool{}},
		[]string{"s-old"}, makePainter(false), func(string, string) {})
	if err == nil {
		t.Fatal("pin succeeded from the degraded local list after remote list failed")
	}
	if code, _ := classify(err); code != exitAuth {
		t.Fatalf("pin err = %v (code %d), want auth exit code", err, code)
	}
	err = pinCommand(st, flags{values: map[string]string{}, bools: map[string]bool{}},
		[]string{"1"}, makePainter(false), func(string, string) {})
	if code, _ := classify(err); code != exitAuth {
		t.Fatalf("numeric pin err = %v (code %d), want auth exit code", err, code)
	}
}

func TestDeletePersistsThroughSaveAfterAndStaleSaveCannotResurrect(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	seed := state.Empty()
	seed.Cookies["hatch_sess"] = "sess"
	seed.ViewerID = "viewer-1"
	seed.Sessions = []state.Session{
		{SessionID: "s-old", Title: "Old chat", UpdatedAt: "2026-01-01T00:00:00Z"},
		{SessionID: "s-new", Title: "New chat", UpdatedAt: "2026-02-01T00:00:00Z"},
	}
	seed.CurrentSession = "s-old"
	if err := state.Save(&seed); err != nil {
		t.Fatal(err)
	}
	stale, err := state.Load()
	if err != nil {
		t.Fatal(err)
	}
	st, err := state.Load()
	if err != nil {
		t.Fatal(err)
	}

	mock := chattest.Start(t, chattest.Options{
		Sessions: mockSessions(),
		Handler: func(method, path string, body []byte) (int, any) {
			return http.StatusOK, map[string]any{"ok": true}
		},
	})
	client := hatch.NewWithURL(&st, httpx.New(nil, ""), mock.URL(), 5*time.Second, nil)
	if err := client.Connect(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	service := chat.New(client, &st, 5*time.Second, nil)

	old := withSessionConnection
	withSessionConnection = func(s *state.State, _ flags, _ func(string, string), fn func(*hatch.Client, *chat.Service) error) error {
		return saveAfter(s, fn(nil, service))
	}
	t.Cleanup(func() { withSessionConnection = old })

	err = deleteCommand(&st, flags{values: map[string]string{}, bools: map[string]bool{"yes": true}},
		[]string{"s-old"}, makePainter(false), func(string, string) {})
	if err != nil {
		t.Fatalf("delete: %v", err)
	}
	loaded, err := state.Load()
	if err != nil {
		t.Fatal(err)
	}
	if loaded.CurrentSession != "" {
		t.Fatalf("current session restored after delete+save: %q", loaded.CurrentSession)
	}
	for _, session := range loaded.Sessions {
		if session.SessionID == "s-old" {
			t.Fatalf("deleted chat resurrected after save: %+v", loaded.Sessions)
		}
	}
	if len(loaded.Sessions) != 1 || loaded.Sessions[0].SessionID != "s-new" {
		t.Fatalf("remaining sessions = %+v", loaded.Sessions)
	}

	if err := state.Save(&stale); err != nil {
		t.Fatal(err)
	}
	after, err := state.Load()
	if err != nil {
		t.Fatal(err)
	}
	if after.CurrentSession != "" {
		t.Fatalf("stale save restored deleted current session: %q", after.CurrentSession)
	}
	for _, session := range after.Sessions {
		if session.SessionID == "s-old" {
			t.Fatalf("stale save resurrected deleted chat: %+v", after.Sessions)
		}
	}
}

func TestPrintRemoteSearchSanitisesTerminalEscapes(t *testing.T) {
	result := chat.SearchResult{Hits: []chat.SearchHit{{
		SessionID: "s\x1b[31m\n1",
		Title:     "Ti\x1b[2Jtle",
		MessageID: "m\x1b[0m\n2",
		Role:      "assistant\n\x1b]52;c;evil",
		Snippet:   "snip\x1b[31m\nnext",
	}}}
	out := captureStdout(t, func() {
		printRemoteSearch(flags{values: map[string]string{}, bools: map[string]bool{}}, result, "q\x1b[2J", makePainter(false))
	})
	if strings.Contains(out, "\x1b") {
		t.Fatalf("remote search output kept terminal escapes: %q", out)
	}
	if !strings.Contains(out, "snip") || !strings.Contains(out, "next") {
		t.Fatalf("remote search output = %q", out)
	}
}

func TestRemoteSearchUsesProvidedLogger(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	old := withSessionConnection
	var gotLog func(string, string)
	withSessionConnection = func(_ *state.State, _ flags, log func(string, string), _ func(*hatch.Client, *chat.Service) error) error {
		gotLog = log
		return nil
	}
	t.Cleanup(func() { withSessionConnection = old })

	var seen string
	err := searchCommandWithLog(
		flags{values: map[string]string{"limit": "5"}, bools: map[string]bool{"remote": true}},
		[]string{"holiday"}, makePainter(false),
		func(message, level string) { seen = message + "/" + level },
	)
	if err != nil {
		t.Fatal(err)
	}
	if gotLog == nil {
		t.Fatal("remote search passed a nil logger")
	}
	gotLog("hello", "verbose")
	if seen != "hello/verbose" {
		t.Fatalf("withSessionConnection got logger that wrote %q", seen)
	}
}

func TestChatsCommandHonoursLimit(t *testing.T) {
	st, service := newMockService(t, chattest.Options{Sessions: []any{
		map[string]any{"session_id": "s-1", "title": "One", "updated_at": "2026-01-01T00:00:00Z"},
		map[string]any{"session_id": "s-2", "title": "Two", "updated_at": "2026-02-01T00:00:00Z"},
		map[string]any{"session_id": "s-3", "title": "Three", "updated_at": "2026-03-01T00:00:00Z"},
	}})
	stubSessionConnection(t, service)

	var err error
	out := captureStdout(t, func() {
		err = chatsCommand(st, flags{values: map[string]string{"limit": "1"}, bools: map[string]bool{}}, makePainter(false), func(string, string) {})
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "s-3") || strings.Contains(out, "s-2") || strings.Contains(out, "s-1") {
		t.Fatalf("--limit 1 output = %q", out)
	}

	out = captureStdout(t, func() {
		err = chatsCommand(st, flags{values: map[string]string{"limit": "2"}, bools: map[string]bool{"json": true}}, makePainter(false), func(string, string) {})
	})
	if err != nil {
		t.Fatal(err)
	}
	var listed []map[string]string
	if err := json.Unmarshal([]byte(out), &listed); err != nil {
		t.Fatalf("json chats output %q: %v", out, err)
	}
	if len(listed) != 2 || listed[0]["session_id"] != "s-3" || listed[1]["session_id"] != "s-2" {
		t.Fatalf("json chats = %#v", listed)
	}

	err = chatsCommand(st, flags{values: map[string]string{"limit": "0"}, bools: map[string]bool{}}, makePainter(false), func(string, string) {})
	if err == nil || classifyCode(err) != exitUsage {
		t.Fatalf("--limit 0 err = %v", err)
	}
}

func classifyCode(err error) int {
	code, _ := classify(err)
	return code
}
