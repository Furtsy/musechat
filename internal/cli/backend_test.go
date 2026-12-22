package cli

import (
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/Furtsy/musechat/internal/accounts"

	"github.com/Furtsy/musechat/internal/chat/chattest"
	"github.com/Furtsy/musechat/internal/state"
)

func TestServiceBackendRenameAndChatSessionCommands(t *testing.T) {
	var capture cliCapture
	st, service := newMockService(t, chattest.Options{
		Sessions: mockSessions(),
		Handler: func(method, path string, body []byte) (int, any) {
			capture.add(method, path, body)
			return http.StatusOK, map[string]any{"ok": true}
		},
	})
	st.CurrentSession = "s-old"
	st.Sessions = []state.Session{{SessionID: "s-old", Title: "Old chat", UpdatedAt: "2026-01-01T00:00:00Z"}}
	b := &serviceBackend{st: st, service: service}

	renamed := b.Command("rename", []string{"Release", "notes"})
	if renamed.Err != nil || !renamed.Refresh || !renamed.StateChanged {
		t.Fatalf("rename outcome = %#v", renamed)
	}
	if len(renamed.Lines) != 1 || renamed.Lines[0] != "Renamed chat to Release notes." {
		t.Fatalf("rename lines = %#v", renamed.Lines)
	}
	requests := capture.all()
	if len(requests) != 1 || requests[0].method != "POST" || requests[0].path != "/session/rename" {
		t.Fatalf("rename request = %+v", requests)
	}
	body := decodeCLIBody(t, requests[0].body)
	if len(body) != 2 || body["session_id"] != "s-old" || body["title"] != "Release notes" {
		t.Fatalf("rename body = %#v", body)
	}
	if st.Sessions[0].Title != "Release notes" {
		t.Fatalf("local title = %q", st.Sessions[0].Title)
	}
	saved, err := state.Load()
	if err != nil {
		t.Fatal(err)
	}
	if saved.CurrentSession != "s-old" || len(saved.Sessions) != 1 || saved.Sessions[0].Title != "Release notes" {
		t.Fatalf("saved state = %#v", saved)
	}

	for _, tc := range []struct {
		name string
		past string
		path string
	}{
		{"pin", "Pinned", "/session/pin"},
		{"unpin", "Unpinned", "/session/unpin"},
		{"archive", "Archived", "/session/archive"},
		{"unarchive", "Unarchived", "/session/unarchive"},
	} {
		before := len(capture.all())
		out := b.Command(tc.name, nil)
		if out.Err != nil || !out.Refresh || !out.StateChanged {
			t.Fatalf("%s outcome = %#v", tc.name, out)
		}
		if len(out.Lines) != 1 || out.Lines[0] != tc.past+" chat s-old." {
			t.Fatalf("%s lines = %#v", tc.name, out.Lines)
		}
		requests := capture.all()
		if len(requests) != before+1 {
			t.Fatalf("%s sent %d new requests", tc.name, len(requests)-before)
		}
		last := requests[len(requests)-1]
		if last.method != "POST" || last.path != tc.path {
			t.Fatalf("%s request = %s %s", tc.name, last.method, last.path)
		}
		body := decodeCLIBody(t, last.body)
		if len(body) != 2 || body["session_id"] != "s-old" || body["method"] != "/api"+tc.path {
			t.Fatalf("%s body = %#v", tc.name, body)
		}
	}

	before := len(capture.all())
	extra := b.Command("pin", []string{"s-other"})
	if extra.Err == nil || !strings.Contains(extra.Err.Error(), "usage: /pin") {
		t.Fatalf("pin with args = %#v", extra)
	}
	if len(capture.all()) != before {
		t.Fatal("pin with args sent a request")
	}
}

func TestServiceBackendChatCommandsNeedOpenChat(t *testing.T) {
	var capture cliCapture
	st, service := newMockService(t, chattest.Options{
		Sessions: mockSessions(),
		Handler: func(method, path string, body []byte) (int, any) {
			capture.add(method, path, body)
			return http.StatusOK, map[string]any{"ok": true}
		},
	})
	st.CurrentSession = ""
	b := &serviceBackend{st: st, service: service}

	cases := []struct {
		name string
		args []string
	}{
		{"rename", []string{"Title"}},
		{"pin", nil},
		{"unpin", nil},
		{"archive", nil},
		{"unarchive", nil},
		{"delete", []string{"--yes"}},
	}
	for _, tc := range cases {
		out := b.Command(tc.name, tc.args)
		if out.Err == nil || !strings.Contains(out.Err.Error(), "there is no open chat") {
			t.Errorf("%s without an open chat = %#v", tc.name, out)
		}
		if out.Refresh || out.StateChanged {
			t.Errorf("%s failed but asked for refresh: %#v", tc.name, out)
		}
	}
	if len(capture.all()) != 0 {
		t.Fatalf("failed commands sent %d requests", len(capture.all()))
	}

	emptyRename := b.Command("rename", []string{"\x1b", "\x07", "\n"})
	if emptyRename.Err == nil || !strings.Contains(emptyRename.Err.Error(), "usage: /rename") {
		t.Fatalf("empty rename = %#v", emptyRename)
	}
}

func TestServiceBackendDeleteChatRequiresYesAndStartsFreshChat(t *testing.T) {
	var capture cliCapture
	st, service := newMockService(t, chattest.Options{
		Sessions: mockSessions(),
		Handler: func(method, path string, body []byte) (int, any) {
			capture.add(method, path, body)
			if strings.HasPrefix(path, "/api/session/list") {
				return http.StatusOK, map[string]any{"sessions": mockSessions()}
			}
			return http.StatusOK, map[string]any{"ok": true}
		},
	})
	st.CurrentSession = "s-old"
	st.Sessions = []state.Session{{SessionID: "s-old", Title: "Old chat", UpdatedAt: "2026-01-01T00:00:00Z"}}
	b := &serviceBackend{st: st, service: service}

	for _, args := range [][]string{nil, {"nope"}, {"--yes", "extra"}} {
		out := b.Command("delete", args)
		if out.Err == nil || !strings.Contains(out.Err.Error(), "--yes") {
			t.Fatalf("delete %v = %#v", args, out)
		}
		if out.Refresh || out.StateChanged {
			t.Fatalf("refused delete %v changed state: %#v", args, out)
		}
	}
	if len(capture.all()) != 0 {
		t.Fatalf("unconfirmed deletes sent %d requests", len(capture.all()))
	}

	out := b.Command("delete", []string{"--yes"})
	if out.Err != nil || !out.Refresh || !out.StateChanged {
		t.Fatalf("delete outcome = %#v", out)
	}
	if len(out.Lines) != 1 || out.Lines[0] != "Deleted chat s-old. Started a new chat." {
		t.Fatalf("delete lines = %#v", out.Lines)
	}
	requests := capture.all()
	if len(requests) != 1 || requests[0].method != "POST" || requests[0].path != "/session/delete" {
		t.Fatalf("delete request = %+v", requests)
	}
	body := decodeCLIBody(t, requests[0].body)
	if len(body) != 2 || body["session_id"] != "s-old" || body["method"] != "/api/session/delete" {
		t.Fatalf("delete body = %#v", body)
	}
	if st.CurrentSession == "" || st.CurrentSession == "s-old" {
		t.Fatalf("current session after delete = %q", st.CurrentSession)
	}
	for _, session := range st.Sessions {
		if session.SessionID == "s-old" {
			t.Fatalf("deleted chat stayed in local state: %#v", st.Sessions)
		}
	}
	saved, err := state.Load()
	if err != nil {
		t.Fatal(err)
	}
	if saved.CurrentSession != st.CurrentSession {
		t.Fatalf("saved current session = %q, want %q", saved.CurrentSession, st.CurrentSession)
	}
	for _, session := range saved.Sessions {
		if session.SessionID == "s-old" {
			t.Fatalf("deleted chat stayed on disk: %#v", saved.Sessions)
		}
	}
	chats, err := b.Chats()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range chats {
		if c.ID == "s-old" {
			t.Fatalf("deleted chat still listed in sidebar: %#v", chats)
		}
	}
	if current := b.Current(); current.ID != st.CurrentSession {
		t.Fatalf("current = %#v, want %q", current, st.CurrentSession)
	}
}

func TestServiceBackendSearchChatsSanitizesAndClips(t *testing.T) {
	var capture cliCapture
	longSnippet := "\x1b[31mred\x07\n" + strings.Repeat("word ", 60)
	st, service := newMockService(t, chattest.Options{
		Sessions: mockSessions(),
		Handler: func(method, path string, body []byte) (int, any) {
			capture.add(method, path, body)
			return http.StatusOK, map[string]any{"result": map[string]any{
				"hits": []any{
					map[string]any{
						"chat_event": map[string]any{
							"id":      "ev-1",
							"payload": map[string]any{"role": "assistant", "display_text": "ignored"},
						},
						"session": map[string]any{"session_id": "s-1", "title": "Holiday\nPlans"},
						"snippet": longSnippet,
					},
					map[string]any{
						"chat_event": map[string]any{
							"id":      "ev-2",
							"payload": map[string]any{"role": "user", "display_text": "second hit"},
						},
						"session": map[string]any{"session_id": "s-2", "title": ""},
					},
				},
				"has_more": true,
			}}
		},
	})
	st.CurrentSession = ""
	b := &serviceBackend{st: st, service: service}

	out := b.Command("search", []string{"holiday", "plans"})
	if out.Err != nil || out.Refresh || out.StateChanged {
		t.Fatalf("search outcome = %#v", out)
	}
	requests := capture.all()
	if len(requests) != 1 || requests[0].method != "GET" || len(requests[0].body) != 0 {
		t.Fatalf("search request = %+v", requests)
	}
	parsed, err := url.Parse(requests[0].path)
	if err != nil {
		t.Fatal(err)
	}
	query := parsed.Query()
	if parsed.Path != "/chat/search" || query.Get("query") != "holiday plans" ||
		query.Get("limit") != strconv.Itoa(defaultSearchLimit) || query.Get("session_id") != "" {
		t.Fatalf("search path = %q, query = %#v", requests[0].path, query)
	}
	for _, line := range out.Lines {
		if strings.ContainsAny(line, "\x1b\x07\r\n") {
			t.Fatalf("search line kept terminal controls or newlines: %q", line)
		}
		if len([]rune(line)) > maxSearchHitLine {
			t.Fatalf("search line is not clipped: %d runes", len([]rune(line)))
		}
	}
	joined := strings.Join(out.Lines, "\n")
	for _, want := range []string{
		"Search results for holiday plans:",
		"1. Holiday Plans (s-1): ",
		"2. s-2: second hit",
		"More matches exist",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("search output lacks %q:\n%s", want, joined)
		}
	}
	if !strings.Contains(joined, "…") {
		t.Errorf("search snippet was not clipped:\n%s", joined)
	}
}

func TestServiceBackendSearchChatsNoMatchesAndUsage(t *testing.T) {
	st, service := newMockService(t, chattest.Options{
		Sessions: mockSessions(),
		Handler: func(method, path string, body []byte) (int, any) {
			return http.StatusOK, map[string]any{"result": map[string]any{"hits": []any{}}}
		},
	})
	b := &serviceBackend{st: st, service: service}

	empty := b.Command("search", []string{"\x1b", "\x07", "\n"})
	if empty.Err == nil || !strings.Contains(empty.Err.Error(), "usage: /search") {
		t.Fatalf("empty search = %#v", empty)
	}
	out := b.Command("search", []string{"zzz"})
	if out.Err != nil || len(out.Lines) != 1 || out.Lines[0] != "No matches for zzz." {
		t.Fatalf("no-match search = %#v", out)
	}
}

func TestServiceBackendAccountListMarksCurrentAndShowsHelp(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	freshLogin(t, "viewer-work", "cookie-work")
	if _, err := accounts.SaveActive("Work"); err != nil {
		t.Fatal(err)
	}
	freshLogin(t, "viewer-home", "cookie-home")
	if _, err := accounts.SaveActive("Home"); err != nil {
		t.Fatal(err)
	}
	b := &serviceBackend{st: &state.State{}}

	lines, err := b.accountList()
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) == 0 || !strings.HasPrefix(lines[0], "* 1. Home") || !strings.HasPrefix(lines[1], "  2. Work") {
		t.Fatalf("lines = %#v", lines)
	}
	if len(lines) != 6 || lines[2] != "" ||
		lines[3] != "/account add        sign in and save another account" ||
		lines[4] != "/account switch <n> switch account" ||
		lines[5] != "/account remove <n> remove account" {
		t.Fatalf("help lines = %#v", lines)
	}

	outcome := b.accountOutcome(nil)
	if outcome.Err != nil || len(outcome.Lines) != len(lines) {
		t.Fatalf("default outcome = %#v", outcome)
	}
}

func TestServiceBackendAccountListWhenNoneSaved(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	b := &serviceBackend{st: &state.State{}}

	lines, err := b.accountList()

	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 1 || lines[0] != "No saved accounts. Use /account add." {
		t.Fatalf("lines = %#v", lines)
	}
}

func TestServiceBackendAccountActions(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	freshLogin(t, "viewer-work", "cookie-work")
	if _, err := accounts.SaveActive("Work"); err != nil {
		t.Fatal(err)
	}
	freshLogin(t, "viewer-home", "cookie-home")
	if _, err := accounts.SaveActive("Home"); err != nil {
		t.Fatal(err)
	}
	b := &serviceBackend{st: &state.State{}}

	added := b.accountOutcome([]string{"add"})
	if added.Err != nil || added.Exec == nil || len(added.Exec.Args) != 3 ||
		added.Exec.Args[1] != "account" || added.Exec.Args[2] != "add" {
		t.Fatalf("add outcome = %#v", added)
	}
	if !strings.Contains(added.Message, "Account add complete") {
		t.Fatalf("add message = %q", added.Message)
	}

	usage := b.accountOutcome([]string{"switch"})
	if usage.Err == nil || !strings.Contains(usage.Err.Error(), "usage: /account switch") || len(usage.Lines) == 0 {
		t.Fatalf("switch usage = %#v", usage)
	}

	missing := b.accountOutcome([]string{"use", "does-not-exist"})
	if missing.Err == nil {
		t.Fatalf("switching to a missing account succeeded: %#v", missing)
	}

	switched := b.accountOutcome([]string{"switch", "Work"})
	if switched.Err != nil || !switched.Quit || !switched.StateChanged || !strings.Contains(switched.Message, "Switched to Work") {
		t.Fatalf("switch outcome = %#v", switched)
	}

	unknown := b.accountOutcome([]string{"bogus"})
	if unknown.Err == nil || !strings.Contains(unknown.Err.Error(), `unknown account command "bogus"`) {
		t.Fatalf("unknown outcome = %#v", unknown)
	}
}

func TestServiceBackendStatusCommandReportsLocalState(t *testing.T) {
	st := &state.State{VMID: "vm-1", CurrentSession: "sess-1"}
	b := &serviceBackend{st: st}

	out := b.Command("status", nil)

	if out.Err != nil || len(out.Lines) != 3 {
		t.Fatalf("outcome = %#v", out)
	}
	if out.Lines[0] != "VM vm-1" || out.Lines[1] != "session sess-1" || out.Lines[2] != "cwd "+currentDir() {
		t.Fatalf("lines = %#v", out.Lines)
	}
}

func TestServiceBackendExportChatRequiresOpenChat(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	b := &serviceBackend{st: &state.State{}}

	_, err := b.ExportChat()

	if err == nil || !strings.Contains(err.Error(), "there is no open chat to export") {
		t.Fatalf("err = %v", err)
	}
}

func TestServiceBackendExportChatWritesCurrentChat(t *testing.T) {
	history := []any{
		map[string]any{"message_id": "u1", "event_name": "message.user", "display_text": "Where to?"},
		map[string]any{"message_id": "a1", "event_name": "message.assistant", "display_text": "Lisbon."},
	}
	st, service := newMockService(t, chattest.Options{Sessions: mockSessions(), StaticHistory: history})
	st.CurrentSession = "s-old"
	t.Chdir(t.TempDir())
	b := &serviceBackend{st: st, service: service}

	path, err := b.ExportChat()

	if err != nil {
		t.Fatal(err)
	}
	if st.CurrentSession != "s-old" {
		t.Fatalf("CurrentSession = %q", st.CurrentSession)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Where to?", "Lisbon."} {
		if !strings.Contains(string(data), want) {
			t.Errorf("export is missing %q:\n%s", want, data)
		}
	}
}

func TestServiceBackendExportChatRejectsEmptyChat(t *testing.T) {
	st, service := newMockService(t, chattest.Options{Sessions: mockSessions(), StaticHistory: []any{}})
	st.CurrentSession = "s-old"
	t.Chdir(t.TempDir())
	b := &serviceBackend{st: st, service: service}

	_, err := b.ExportChat()

	if err == nil || !strings.Contains(err.Error(), "the open chat is empty") {
		t.Fatalf("err = %v", err)
	}
}
