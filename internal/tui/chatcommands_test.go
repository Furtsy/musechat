package tui

import (
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

type chatCommandCall struct {
	name string
	args []string
}

type chatCommandBackend struct {
	Backend
	out   Outcome
	calls []chatCommandCall
}

func (b *chatCommandBackend) Command(name string, args []string) Outcome {
	b.calls = append(b.calls, chatCommandCall{name: name, args: append([]string(nil), args...)})
	return b.out
}

func runChatCommand(t *testing.T, text string, out Outcome) (*Model, *chatCommandBackend) {
	t.Helper()
	be := &chatCommandBackend{Backend: NewDemoBackend(fixedNow), out: out}
	m := newModelWith(t, be, 100, 30, false)
	typeText(m, text)
	m.menu.close()
	run(t, m, press(m, tea.KeyMsg{Type: tea.KeyEnter}))
	return m, be
}

func TestChatManagementCommandsListedInMenuAndHelp(t *testing.T) {
	want := []string{"/rename", "/pin", "/unpin", "/archive", "/unarchive", "/delete", "/search"}
	listed := make(map[string]bool)
	for _, c := range SlashCommands {
		listed[c.Name] = true
		if c.Desc == "" {
			t.Errorf("%s has no description", c.Name)
		}
	}
	help := helpMarkdown()
	plain := New(false, false).PlainHelp()
	for _, name := range want {
		if !listed[name] {
			t.Errorf("SlashCommands lacks %s", name)
		}
		if !strings.Contains(help, name) {
			t.Errorf("/help lacks %s", name)
		}
		if !strings.Contains(plain, name) {
			t.Errorf("PlainHelp lacks %s", name)
		}
	}
	m := newTestModel(t, 100, 30, false)
	typeText(m, "/")
	if len(m.menu.items) != len(SlashCommands) {
		t.Fatalf("menu items = %d, want %d", len(m.menu.items), len(SlashCommands))
	}
	for _, name := range want {
		found := false
		for _, item := range m.menu.items {
			if item.Name == name {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("slash menu lacks %s", name)
		}
	}
}

func TestChatManagementSlashDispatch(t *testing.T) {
	cases := []struct {
		text string
		name string
		args []string
	}{
		{"/rename Release notes", "rename", []string{"Release", "notes"}},
		{"/pin", "pin", nil},
		{"/unpin", "unpin", nil},
		{"/archive", "archive", nil},
		{"/unarchive", "unarchive", nil},
		{"/delete --yes", "delete", []string{"--yes"}},
		{"/search holiday plans", "search", []string{"holiday", "plans"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, be := runChatCommand(t, tc.text, Outcome{Lines: []string{"done"}})
			if len(be.calls) != 1 {
				t.Fatalf("calls = %#v", be.calls)
			}
			if be.calls[0].name != tc.name || !slices.Equal(be.calls[0].args, tc.args) {
				t.Fatalf("call = %#v, want %s %v", be.calls[0], tc.name, tc.args)
			}
			if last := m.msgs[len(m.msgs)-1]; last.Role != RoleInfo || !strings.Contains(last.Text, "done") {
				t.Fatalf("last message = %#v", last)
			}
		})
	}
}

func TestChatManagementUsageAndDeleteRefusal(t *testing.T) {
	cases := []struct {
		text string
		want string
	}{
		{"/rename", "usage: /rename"},
		{"/search", "usage: /search"},
		{"/delete", "--yes"},
		{"/delete nope", "--yes"},
		{"/delete --yes please", "--yes"},
	}
	for _, tc := range cases {
		m, be := runChatCommand(t, tc.text, Outcome{Lines: []string{"should not run"}})
		if len(be.calls) != 0 {
			t.Fatalf("%s reached the backend: %#v", tc.text, be.calls)
		}
		last := m.msgs[len(m.msgs)-1]
		if last.Role != RoleError || !strings.Contains(last.Text, tc.want) {
			t.Fatalf("%s -> %#v, want error containing %q", tc.text, last, tc.want)
		}
	}
}

func TestChatCommandRefreshReplacesDeletedChatAndClearsConversation(t *testing.T) {
	be := &refreshBackend{
		Backend: NewDemoBackend(fixedNow),
		chats:   []ChatInfo{{ID: "old", Title: "Old chat"}},
		current: ChatInfo{ID: "old", Title: "Old chat"},
	}
	m := newModelWith(t, be, 100, 30, false)
	if len(m.msgs) == 0 {
		t.Fatal("test needs a non-empty conversation before delete")
	}
	typeText(m, "/delete --yes")
	m.menu.close()
	run(t, m, press(m, tea.KeyMsg{Type: tea.KeyEnter}))
	if m.busy {
		t.Fatal("refresh must clear busy")
	}
	if m.current.ID != "fresh" || len(m.chats) != 1 || m.chats[0].ID != "fresh" {
		t.Fatalf("after refresh: current=%#v chats=%#v", m.current, m.chats)
	}
	if len(m.msgs) != 0 {
		t.Fatalf("deleted chat conversation was kept: %#v", m.msgs)
	}
}

func TestChatCommandRefreshKeepsConversationWhenChatIsSame(t *testing.T) {
	be := &refreshBackend{
		Backend: NewDemoBackend(fixedNow),
		chats:   []ChatInfo{{ID: "old", Title: "Old chat"}},
		current: ChatInfo{ID: "old", Title: "Old chat"},
	}
	m := newModelWith(t, be, 100, 30, false)
	before := len(m.msgs)
	first := m.msgs[0].Text
	typeText(m, "/rename Renamed chat")
	m.menu.close()
	run(t, m, press(m, tea.KeyMsg{Type: tea.KeyEnter}))
	if m.current.Title != "Renamed chat" || m.chats[0].Title != "Renamed chat" {
		t.Fatalf("after refresh: current=%#v chats=%#v", m.current, m.chats)
	}
	if len(m.msgs) <= before || m.msgs[0].Text != first {
		t.Fatalf("rename dropped the conversation: %d -> %d", before, len(m.msgs))
	}
}

type refreshBackend struct {
	Backend
	chats   []ChatInfo
	current ChatInfo
}

func (b *refreshBackend) Chats() ([]ChatInfo, error) {
	return append([]ChatInfo(nil), b.chats...), nil
}

func (b *refreshBackend) Current() ChatInfo { return b.current }

func (b *refreshBackend) Command(name string, _ []string) Outcome {
	if name == "delete" {
		b.chats = []ChatInfo{{ID: "fresh", Title: "New chat"}}
		b.current = ChatInfo{ID: "fresh", Title: "New chat"}
		return Outcome{Lines: []string{"Deleted chat old. Started a new chat."}, Refresh: true, StateChanged: true}
	}
	b.chats = []ChatInfo{{ID: "old", Title: "Renamed chat"}}
	b.current = ChatInfo{ID: "old", Title: "Renamed chat"}
	return Outcome{Lines: []string{"Renamed chat to Renamed chat."}, Refresh: true, StateChanged: true}
}

func TestDemoBackendRefusesChatManagement(t *testing.T) {
	b := NewDemoBackend(fixedNow)
	for _, name := range []string{"rename", "pin", "unpin", "archive", "unarchive", "delete", "search"} {
		out := b.Command(name, nil)
		if out.Err == nil || !strings.Contains(out.Err.Error(), "demo mode") {
			t.Errorf("%s outcome = %#v", name, out)
		}
	}
}

func TestPlainREPLChatManagementCommands(t *testing.T) {
	be := &plainFakeBackend{outcomes: map[string]Outcome{
		"rename Release notes": {Lines: []string{"Renamed chat to Release notes."}, StateChanged: true},
		"pin":                  {Lines: []string{"Pinned chat s-1."}, StateChanged: true},
		"unpin":                {Lines: []string{"Unpinned chat s-1."}, StateChanged: true},
		"archive":              {Lines: []string{"Archived chat s-1."}, StateChanged: true},
		"unarchive":            {Lines: []string{"Unarchived chat s-1."}, StateChanged: true},
		"delete --yes":         {Lines: []string{"Deleted chat s-1. Started a new chat."}, StateChanged: true},
		"search holiday plans": {Lines: []string{"Search results for holiday plans:", "1. Trip (s-1): sunny"}},
	}}
	repl, out, errOut := newPlainHarness(t, be)
	repl.StdinIsTTY = true

	for _, tc := range []struct {
		text string
		want string
	}{
		{"/rename Release notes", "Renamed chat to Release notes."},
		{"/pin", "Pinned chat s-1."},
		{"/unpin", "Unpinned chat s-1."},
		{"/archive", "Archived chat s-1."},
		{"/unarchive", "Unarchived chat s-1."},
		{"/delete --yes", "Deleted chat s-1. Started a new chat."},
		{"/search holiday plans", "1. Trip (s-1): sunny"},
	} {
		out.Reset()
		repl.HandleSlash(tc.text)
		if !strings.Contains(out.String(), tc.want) {
			t.Fatalf("%s output = %q, want %q", tc.text, out.String(), tc.want)
		}
		if errOut.Len() != 0 {
			t.Fatalf("%s stderr = %q", tc.text, errOut.String())
		}
	}
	if !repl.StateChanged() {
		t.Fatal("chat mutations must surface StateChanged in PlainREPL")
	}
}

func TestPlainREPLDeleteRequiresYesAndTTY(t *testing.T) {
	be := &plainFakeBackend{outcomes: map[string]Outcome{
		"delete --yes": {Lines: []string{"Deleted chat s-1."}, StateChanged: true},
	}}
	repl, _, errOut := newPlainHarness(t, be)

	// Non-TTY refuses even with --yes, like /account remove.
	repl.HandleSlash("/delete --yes")
	if !strings.Contains(errOut.String(), "disabled when stdin is not a terminal") || len(be.commandCall) != 0 {
		t.Fatalf("non-TTY delete: stderr=%q calls=%v", errOut.String(), be.commandCall)
	}

	repl.StdinIsTTY = true
	for _, text := range []string{"/delete", "/delete nope", "/delete --yes extra"} {
		errOut.Reset()
		repl.HandleSlash(text)
		if !strings.Contains(errOut.String(), "--yes") || len(be.commandCall) != 0 {
			t.Fatalf("%s: stderr=%q calls=%v", text, errOut.String(), be.commandCall)
		}
	}

	errOut.Reset()
	repl.HandleSlash("/delete --yes")
	if lastCommand(be) != "delete --yes" || errOut.Len() != 0 {
		t.Fatalf("confirmed delete: call=%q stderr=%q", lastCommand(be), errOut.String())
	}
}

func TestPlainREPLChatUsageErrors(t *testing.T) {
	be := &plainFakeBackend{}
	repl, _, errOut := newPlainHarness(t, be)
	repl.StdinIsTTY = true

	cases := map[string]string{
		"/rename": UsageRename,
		"/search": UsageSearch,
	}
	for text, want := range cases {
		errOut.Reset()
		repl.HandleSlash(text)
		if !strings.Contains(errOut.String(), want) {
			t.Errorf("%s stderr = %q, want %q", text, errOut.String(), want)
		}
	}
	if len(be.commandCall) != 0 {
		t.Fatalf("usage errors reached the backend: %v", be.commandCall)
	}
}
