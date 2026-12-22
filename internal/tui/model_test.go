package tui

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

var fixedNow = time.Date(2026, time.January, 15, 11, 26, 0, 0, time.Local)

func newTestModel(t *testing.T, w, h int, color bool) *Model {
	t.Helper()
	backend := NewDemoBackend(fixedNow)
	backend.(*demoBackend).delay = 0
	return newModelWith(t, backend, w, h, color)
}

func newModelWith(t *testing.T, backend Backend, w, h int, color bool) *Model {
	t.Helper()
	m := NewModel(Options{
		Backend: backend, Color: color, Profile: termenv.TrueColor, Demo: true,
		Now: func() time.Time { return fixedNow },
	})
	m.SetSize(w, h)
	m.Update(m.loadInitial()())
	return m
}

func press(m *Model, k tea.KeyMsg) tea.Cmd {
	_, cmd := m.Update(k)
	return cmd
}

func typeText(m *Model, text string) {
	for _, r := range text {
		press(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
}

// run executes a command and feeds its messages back, ignoring spinner ticks.
func run(t *testing.T, m *Model, cmd tea.Cmd) {
	t.Helper()
	if cmd == nil {
		return
	}
	switch msg := cmd().(type) {
	case nil, spinMsg:
	case tea.BatchMsg:
		for _, c := range msg {
			run(t, m, c)
		}
	default:
		_, next := m.Update(msg)
		run(t, m, next)
	}
}

func checkFrame(t *testing.T, m *Model, label string) {
	t.Helper()
	view := m.View()
	lines := strings.Split(view, "\n")
	if len(lines) != m.h {
		t.Fatalf("%s: %d rows, want %d", label, len(lines), m.h)
	}
	for i, line := range lines {
		if w := ansi.StringWidth(line); w > m.w {
			t.Fatalf("%s: row %d is %d cells, limit %d: %q", label, i, w, m.w, ansi.Strip(line))
		}
	}
}

func TestViewFitsEverySizeAndState(t *testing.T) {
	sizes := [][2]int{{10, 5}, {20, 8}, {40, 12}, {60, 20}, {79, 24}, {80, 24}, {110, 32}, {120, 40}, {140, 40}, {250, 70}}
	states := map[string]func(*Model){
		"plain":   func(*Model) {},
		"menu":    func(m *Model) { typeText(m, "/") },
		"help":    func(m *Model) { press(m, tea.KeyMsg{Type: tea.KeyF1}) },
		"sidebar": func(m *Model) { press(m, tea.KeyMsg{Type: tea.KeyTab}) },
		"overlay": func(m *Model) { press(m, tea.KeyMsg{Type: tea.KeyCtrlB}) },
		"multi": func(m *Model) {
			typeText(m, "one")
			press(m, tea.KeyMsg{Type: tea.KeyCtrlJ})
			typeText(m, "two words here")
		},
		"welcome":  func(m *Model) { press(m, tea.KeyMsg{Type: tea.KeyCtrlN}) },
		"thinking": func(m *Model) { m.pending = &pending{cancel: func() {}}; m.busy = true },
		"scrolled": func(m *Model) { press(m, tea.KeyMsg{Type: tea.KeyPgUp}); m.addMessage(RoleMuse, "new") },
		"cjk":      func(m *Model) { m.addMessage(RoleUser, strings.Repeat("你好世界 ", 30)) },
	}
	for _, color := range []bool{true, false} {
		for _, size := range sizes {
			for name, setup := range states {
				m := newTestModel(t, size[0], size[1], color)
				setup(m)
				checkFrame(t, m, name)
			}
		}
	}
}

func TestNoColorViewHasNoEscapes(t *testing.T) {
	m := newTestModel(t, 100, 30, false)
	if strings.Contains(m.View(), "\x1b") {
		t.Fatal("no-color view contains ANSI escapes")
	}
	for _, want := range []string{"◆ musechat", "CHATS", "Main chat", "Message your Muse", "[Tab]"} {
		if !strings.Contains(m.View(), want) {
			t.Fatalf("plain view lacks %q:\n%s", want, m.View())
		}
	}
}

func TestMainViewContent(t *testing.T) {
	m := newTestModel(t, 110, 32, true)
	view := ansi.Strip(m.View())
	for _, want := range []string{
		"demo", "Demo mode: sample data, nothing is sent to Muse", "Main chat", "Demo account",
		"+ new", "Trip to Lisbon", "4m", "2h", "1d", "◆ Muse  11:22 AM", "Can you plan my week?",
		"Your week, at a glance", "• Mon", "↵ send · ⌥↵ newline · / commands", "Tab", "chats", "^C", "quit",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("view lacks %q", want)
		}
	}
}

func TestWelcomeForEmptyChat(t *testing.T) {
	m := newTestModel(t, 100, 30, true)
	press(m, tea.KeyMsg{Type: tea.KeyCtrlN})
	view := ansi.Strip(m.View())
	if !strings.Contains(view, "Muse is ready.") || !strings.Contains(view, "Type a message, or / for commands.") {
		t.Fatalf("welcome missing:\n%s", view)
	}
	if !strings.ContainsAny(view, "▀▄█") {
		t.Fatal("mascot missing")
	}
}

func TestSlashMenuSelection(t *testing.T) {
	m := newTestModel(t, 100, 30, false)
	typeText(m, "/h")
	if got := m.menu.items; len(got) != 2 || got[0].Name != "/help" || got[1].Name != "/history" {
		t.Fatalf("menu = %#v", got)
	}
	view := m.View()
	if !strings.Contains(view, "/help") || !strings.Contains(view, "/history") {
		t.Fatal("view is missing menu commands")
	}
	m.menu.selected = 1
	press(m, tea.KeyMsg{Type: tea.KeyTab})
	if m.input.Value() != "/history" {
		t.Fatalf("tab selected %q", m.input.Value())
	}
	if m.menu.open() || m.focus != focusInput {
		t.Fatal("tab on a menu must complete, not move focus")
	}
}

func TestAccountSlashSubcommands(t *testing.T) {
	m := newTestModel(t, 100, 30, false)
	typeText(m, "/account ")
	want := []string{"/account add", "/account switch", "/account remove", "/account current"}
	if len(m.menu.items) != len(want) {
		t.Fatalf("menu = %#v", m.menu.items)
	}
	for i := range want {
		if m.menu.items[i].Name != want[i] {
			t.Fatalf("menu = %#v", m.menu.items)
		}
	}
	m.menu.selected = 2
	press(m, tea.KeyMsg{Type: tea.KeyTab})
	if m.input.Value() != "/account remove " {
		t.Fatalf("tab selected %q", m.input.Value())
	}
}

func TestSlashMenuArrowNavigation(t *testing.T) {
	m := newTestModel(t, 100, 30, false)
	typeText(m, "/")
	if len(m.menu.items) != len(SlashCommands) {
		t.Fatalf("menu = %#v", m.menu.items)
	}
	press(m, tea.KeyMsg{Type: tea.KeyDown})
	if m.menu.selected != 1 {
		t.Fatalf("selected = %d", m.menu.selected)
	}
	press(m, tea.KeyMsg{Type: tea.KeyUp})
	press(m, tea.KeyMsg{Type: tea.KeyUp})
	if m.menu.selected != len(SlashCommands)-1 {
		t.Fatalf("selection must wrap, got %d", m.menu.selected)
	}
	press(m, tea.KeyMsg{Type: tea.KeyEsc})
	if m.menu.open() {
		t.Fatal("esc must close the menu")
	}
}

func TestEnterRunsHighlightedCommand(t *testing.T) {
	m := newTestModel(t, 100, 30, false)
	typeText(m, "/he")
	run(t, m, press(m, tea.KeyMsg{Type: tea.KeyEnter}))
	last := m.msgs[len(m.msgs)-1]
	if last.Role != RoleHelp || !strings.Contains(last.Text, "/history") {
		t.Fatalf("last message = %#v", last)
	}
	typeText(m, "/op")
	press(m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.input.Value() != "/open " {
		t.Fatalf("a command that needs an argument must be completed, got %q", m.input.Value())
	}
}

func TestBusyRejectsStateChangingCommand(t *testing.T) {
	m := newTestModel(t, 100, 30, false)
	m.busy = true
	typeText(m, "/new")
	press(m, tea.KeyMsg{Type: tea.KeyEnter})
	if last := m.msgs[len(m.msgs)-1]; !strings.Contains(last.Text, "busy") {
		t.Fatalf("messages = %#v", last)
	}
	if m.input.Value() != "/new" {
		t.Fatal("a rejected command must stay in the input")
	}
}

func TestUnknownAndUsageCommands(t *testing.T) {
	m := newTestModel(t, 100, 30, false)
	for text, want := range map[string]string{"/nope": "Unknown command /nope", "/open": "usage: /open"} {
		typeText(m, text)
		m.menu.close()
		run(t, m, press(m, tea.KeyMsg{Type: tea.KeyEnter}))
		if last := m.msgs[len(m.msgs)-1]; last.Role != RoleError || !strings.Contains(last.Text, want) {
			t.Fatalf("%s -> %#v", text, last)
		}
	}
}

func TestSendStreamsReply(t *testing.T) {
	m := newTestModel(t, 100, 30, true)
	before := len(m.msgs)
	typeText(m, "hello there")
	press(m, tea.KeyMsg{Type: tea.KeyEnter})
	if !m.busy || m.pending == nil {
		t.Fatal("send must mark the model busy")
	}
	if !strings.Contains(ansi.Strip(m.View()), thinkingMsg) {
		t.Fatal("thinking row missing while the reply is pending")
	}
	sawPartial := false
	for msg := range m.pending.ch {
		m.Update(msg)
		if _, ok := msg.(partialMsg); ok {
			sawPartial = true
			if m.stream < 0 || m.msgs[m.stream].Role != RoleMuse {
				t.Fatal("a partial must grow a Muse message")
			}
			checkFrame(t, m, "streaming")
		}
		if _, ok := msg.(replyMsg); ok {
			break
		}
	}
	if !sawPartial {
		t.Fatal("no partial text arrived")
	}
	if m.busy || m.pending != nil || m.stream != -1 {
		t.Fatalf("model still busy: busy=%v pending=%v stream=%d", m.busy, m.pending != nil, m.stream)
	}
	if len(m.msgs) != before+2 || m.msgs[before].Role != RoleUser || m.msgs[before+1].Role != RoleMuse {
		t.Fatalf("messages = %#v", m.msgs[before:])
	}
	if m.chats[0].ID != m.current.ID {
		t.Fatal("the active chat must move to the top of the list")
	}
}

type slowBackend struct{ Backend }

func (slowBackend) Send(ctx context.Context, _ string, _ func(string)) (string, error) {
	<-ctx.Done()
	return "", ctx.Err()
}

func TestEscCancelsPendingReply(t *testing.T) {
	m := newModelWith(t, slowBackend{NewDemoBackend(fixedNow)}, 100, 30, false)
	typeText(m, "wait for me")
	cmd := press(m, tea.KeyMsg{Type: tea.KeyEnter})
	press(m, tea.KeyMsg{Type: tea.KeyEsc})
	run(t, m, cmd)
	if m.busy || m.pending != nil {
		t.Fatal("cancel must end the pending reply")
	}
	if last := m.msgs[len(m.msgs)-1]; last.Role != RoleInfo || last.Text != "Canceled." {
		t.Fatalf("last = %#v", last)
	}
}

func TestSecondMessageWhileBusyKeepsInput(t *testing.T) {
	m := newModelWith(t, slowBackend{NewDemoBackend(fixedNow)}, 100, 30, false)
	typeText(m, "first")
	cmd := press(m, tea.KeyMsg{Type: tea.KeyEnter})
	typeText(m, "second")
	press(m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.input.Value() != "second" || !strings.Contains(m.msgs[len(m.msgs)-1].Text, "still answering") {
		t.Fatalf("value=%q last=%#v", m.input.Value(), m.msgs[len(m.msgs)-1])
	}
	press(m, tea.KeyMsg{Type: tea.KeyEsc})
	run(t, m, cmd)
}

func TestNewlineKeysAndSend(t *testing.T) {
	m := newTestModel(t, 100, 30, false)
	typeText(m, "a")
	press(m, tea.KeyMsg{Type: tea.KeyEnter, Alt: true})
	typeText(m, "b")
	press(m, tea.KeyMsg{Type: tea.KeyCtrlJ})
	typeText(m, "c")
	if m.input.Value() != "a\nb\nc" || m.input.LineCount() != 3 {
		t.Fatalf("value = %q", m.input.Value())
	}
	checkFrame(t, m, "multiline")
	before := len(m.msgs)
	run(t, m, press(m, tea.KeyMsg{Type: tea.KeyEnter}))
	if m.msgs[before].Text != "a\nb\nc" || m.input.Value() != "" {
		t.Fatalf("sent %q, input %q", m.msgs[before].Text, m.input.Value())
	}
}

func TestInputHistory(t *testing.T) {
	m := newTestModel(t, 100, 30, false)
	m.history.push("one")
	m.history.push("two")
	up, down := tea.KeyMsg{Type: tea.KeyUp}, tea.KeyMsg{Type: tea.KeyDown}
	steps := []struct {
		key  tea.KeyMsg
		want string
	}{{up, "two"}, {up, "one"}, {up, "one"}, {down, "two"}, {down, ""}, {down, ""}}
	for i, step := range steps {
		press(m, step.key)
		if m.input.Value() != step.want {
			t.Fatalf("step %d: input = %q, want %q", i, m.input.Value(), step.want)
		}
	}
	typeText(m, "draft")
	press(m, up)
	if m.input.Value() != "draft" {
		t.Fatalf("history must not replace typed text, got %q", m.input.Value())
	}
}

func TestSidebarNavigationOpensChat(t *testing.T) {
	m := newTestModel(t, 110, 32, false)
	press(m, tea.KeyMsg{Type: tea.KeyTab})
	if m.focus != focusSidebar {
		t.Fatal("tab must focus the chat list")
	}
	press(m, tea.KeyMsg{Type: tea.KeyDown})
	if m.cursor != 1 {
		t.Fatalf("cursor = %d", m.cursor)
	}
	run(t, m, press(m, tea.KeyMsg{Type: tea.KeyEnter}))
	if m.current.Title != "Trip to Lisbon" || m.focus != focusInput {
		t.Fatalf("current = %#v focus=%v", m.current, m.focus)
	}
	if !strings.Contains(ansi.Strip(m.View()), "Three days in Lisbon") {
		t.Fatal("history of the opened chat is not shown")
	}
	press(m, tea.KeyMsg{Type: tea.KeyTab})
	press(m, tea.KeyMsg{Type: tea.KeyEsc})
	if m.focus != focusInput {
		t.Fatal("esc must return focus to the input")
	}
	typeText(m, "/open 1")
	run(t, m, press(m, tea.KeyMsg{Type: tea.KeyEnter}))
	if m.current.Title != "Main chat" {
		t.Fatalf("/open 1 -> %#v", m.current)
	}
}

func TestNewChatShortcuts(t *testing.T) {
	m := newTestModel(t, 110, 32, false)
	press(m, tea.KeyMsg{Type: tea.KeyCtrlN})
	if !strings.HasPrefix(m.current.ID, "demo-new-") || len(m.msgs) != 0 || m.chats[0].ID != m.current.ID {
		t.Fatalf("current = %#v msgs=%d", m.current, len(m.msgs))
	}
	press(m, tea.KeyMsg{Type: tea.KeyTab})
	press(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'n'}})
	if m.chats[0].ID == m.current.ID && len(m.chats) < 8 {
		t.Fatalf("n in the sidebar must start another chat, chats=%d", len(m.chats))
	}
}

func TestNarrowSidebarOverlay(t *testing.T) {
	m := newTestModel(t, 60, 20, false)
	if strings.Contains(m.View(), "CHATS") {
		t.Fatal("the chat list must be hidden below 80 columns")
	}
	press(m, tea.KeyMsg{Type: tea.KeyCtrlB})
	view := m.View()
	if !strings.Contains(view, "CHATS") || !strings.Contains(view, "Sourdough lab") {
		t.Fatalf("overlay missing:\n%s", view)
	}
	press(m, tea.KeyMsg{Type: tea.KeyDown})
	run(t, m, press(m, tea.KeyMsg{Type: tea.KeyEnter}))
	if m.overlay || m.current.Title != "Trip to Lisbon" {
		t.Fatalf("overlay=%v current=%#v", m.overlay, m.current)
	}
	press(m, tea.KeyMsg{Type: tea.KeyTab})
	if !m.overlay {
		t.Fatal("tab must open the overlay on a narrow screen")
	}
	press(m, tea.KeyMsg{Type: tea.KeyEsc})
	if m.overlay || m.focus != focusInput {
		t.Fatal("esc must close the overlay")
	}
}

func TestWideSidebarToggle(t *testing.T) {
	m := newTestModel(t, 100, 30, false)
	press(m, tea.KeyMsg{Type: tea.KeyCtrlB})
	if strings.Contains(m.View(), "CHATS") {
		t.Fatal("ctrl+b must hide the list")
	}
	checkFrame(t, m, "hidden sidebar")
	press(m, tea.KeyMsg{Type: tea.KeyTab})
	if !strings.Contains(m.View(), "CHATS") {
		t.Fatal("tab must bring the list back")
	}
}

func TestScrollFollowAndNewMessagesChip(t *testing.T) {
	m := newTestModel(t, 80, 24, true)
	for i := range 30 {
		m.addMessage(RoleMuse, "filler message "+strings.Repeat("x", i))
	}
	m.syncConv()
	if !m.conv.follow || m.conv.offset == 0 {
		t.Fatalf("a long chat must follow the bottom: %+v", m.conv)
	}
	bottom := m.conv.offset
	press(m, tea.KeyMsg{Type: tea.KeyPgUp})
	if m.conv.follow || m.conv.offset >= bottom {
		t.Fatalf("pgup must scroll up: %+v", m.conv)
	}
	held := m.conv.offset
	m.addMessage(RoleMuse, "arrived while reading")
	m.syncConv()
	if m.conv.offset != held || !m.conv.unseen {
		t.Fatalf("reader must stay put: %+v", m.conv)
	}
	if !strings.Contains(ansi.Strip(m.View()), "↓ new messages") {
		t.Fatal("new messages chip missing")
	}
	checkFrame(t, m, "chip")
	_, _ = m.Update(tea.MouseMsg{Button: tea.MouseButtonWheelUp, Action: tea.MouseActionPress, X: 60, Y: 5})
	if m.conv.offset >= held {
		t.Fatal("wheel up must scroll")
	}
	for range 30 {
		press(m, tea.KeyMsg{Type: tea.KeyPgDown})
	}
	if !m.conv.follow || m.conv.unseen {
		t.Fatalf("scrolling to the end must resume following: %+v", m.conv)
	}
	press(m, tea.KeyMsg{Type: tea.KeyCtrlU})
	press(m, tea.KeyMsg{Type: tea.KeyCtrlD})
	if !m.conv.follow {
		t.Fatalf("half pages must return to the bottom: %+v", m.conv)
	}
}

func TestResizeKeepsFrameValid(t *testing.T) {
	m := newTestModel(t, 120, 40, true)
	for _, size := range [][2]int{{60, 20}, {90, 30}, {20, 8}, {200, 60}} {
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		checkFrame(t, m, "resize")
	}
}

func TestHelpOverlayAndQuit(t *testing.T) {
	m := newTestModel(t, 100, 30, false)
	press(m, tea.KeyMsg{Type: tea.KeyF1})
	if !strings.Contains(m.View(), "Keyboard") || !strings.Contains(m.View(), "Alt+Enter") {
		t.Fatal("help overlay missing")
	}
	press(m, tea.KeyMsg{Type: tea.KeyEsc})
	if strings.Contains(m.View(), "Keyboard") {
		t.Fatal("esc must close help")
	}
	cmd := press(m, tea.KeyMsg{Type: tea.KeyCtrlC})
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("ctrl+c must quit")
	}
}

type outcomeBackend struct {
	Backend
	out Outcome
}

func (b outcomeBackend) Command(string, []string) Outcome { return b.out }

func TestCommandOutcomes(t *testing.T) {
	quit := outcomeBackend{Backend: NewDemoBackend(fixedNow), out: Outcome{Quit: true, StateChanged: true, Message: "bye"}}
	m := newModelWith(t, quit, 100, 30, false)
	typeText(m, "/account switch 1")
	m.menu.close()
	var quitCmd tea.Cmd
	cmd := press(m, tea.KeyMsg{Type: tea.KeyEnter})
	for _, c := range cmd().(tea.BatchMsg) {
		if msg := c(); msg != nil {
			if _, ok := msg.(spinMsg); ok {
				continue
			}
			_, quitCmd = m.Update(msg)
		}
	}
	if quitCmd == nil || !m.Result().StateChanged || m.Result().Message != "bye" {
		t.Fatalf("result = %#v", m.Result())
	}

	lines := outcomeBackend{Backend: NewDemoBackend(fixedNow), out: Outcome{Lines: []string{"* 1. one", "  2. two"}, Err: context.DeadlineExceeded}}
	m = newModelWith(t, lines, 100, 30, false)
	typeText(m, "/accounts")
	m.menu.close()
	run(t, m, press(m, tea.KeyMsg{Type: tea.KeyEnter}))
	view := m.View()
	if !strings.Contains(view, "2. two") || !strings.Contains(view, "deadline") {
		t.Fatalf("outcome not shown:\n%s", view)
	}
}

func TestRelTime(t *testing.T) {
	now := fixedNow
	for _, tc := range []struct {
		age  time.Duration
		want string
	}{
		{10 * time.Second, "now"}, {4 * time.Minute, "4m"}, {2 * time.Hour, "2h"}, {26 * time.Hour, "1d"},
		{6 * 24 * time.Hour, "6d"}, {15 * 24 * time.Hour, "2w"}, {400 * 24 * time.Hour, "1y"},
	} {
		if got := relTime(now.Add(-tc.age), now); got != tc.want {
			t.Errorf("relTime(%s) = %q, want %q", tc.age, got, tc.want)
		}
	}
	if relTime(time.Time{}, now) != "" {
		t.Error("zero time must render empty")
	}
}

func TestSnapshot(t *testing.T) {
	for _, size := range [][2]int{{60, 20}, {80, 24}, {110, 32}, {140, 40}} {
		out := Snapshot(size[0], size[1], true)
		if !strings.HasSuffix(out, "\n") || !strings.Contains(out, "\x1b[38;2;75;147;255m") {
			t.Fatalf("snapshot must be TrueColor ANSI text, got %q", out[:40])
		}
		lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
		if len(lines) != size[1] {
			t.Fatalf("%dx%d: %d rows", size[0], size[1], len(lines))
		}
		for _, line := range lines {
			if ansi.StringWidth(line) > size[0] {
				t.Fatalf("%dx%d: row too wide: %q", size[0], size[1], ansi.Strip(line))
			}
		}
	}
	plain := Snapshot(110, 32, false)
	if strings.Contains(plain, "\x1b") || !strings.Contains(plain, demoBanner) {
		t.Fatal("plain snapshot must carry no escapes and the demo banner")
	}
	first, second := Snapshot(110, 32, true), Snapshot(110, 32, true)
	if first != second {
		t.Fatal("snapshot must be reproducible")
	}
}

func TestDemoBackendIsSelfContained(t *testing.T) {
	b := NewDemoBackend(fixedNow)
	chats, _ := b.Chats()
	if len(chats) != 6 || chats[0].Title != "Main chat" {
		t.Fatalf("chats = %#v", chats)
	}
	if _, err := b.Open("missing"); err == nil {
		t.Fatal("unknown chat accepted")
	}
	if out := b.Command("account", []string{"add"}); out.Exec != nil || out.Quit {
		t.Fatalf("demo must not run account actions: %#v", out)
	}
}

func TestInputKeepsManyLinesAndPastes(t *testing.T) {
	m := newTestModel(t, 100, 30, true)
	for i := range 8 {
		typeText(m, "line")
		if i < 7 {
			press(m, tea.KeyMsg{Type: tea.KeyCtrlJ})
		}
	}
	if m.input.LineCount() != 8 {
		t.Fatalf("typed 8 lines, input holds %d", m.input.LineCount())
	}
	checkFrame(t, m, "8 lines")
	m.input.Reset()
	var paste []string
	for i := range 20 {
		paste = append(paste, "pasted line "+strings.Repeat("x", i))
	}
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(strings.Join(paste, "\n")), Paste: true})
	if m.input.LineCount() != 20 || m.input.Value() != strings.Join(paste, "\n") {
		t.Fatalf("paste kept %d of 20 lines", m.input.LineCount())
	}
	m.fitInput()
	checkFrame(t, m, "paste")
	before := len(m.msgs)
	run(t, m, press(m, tea.KeyMsg{Type: tea.KeyEnter}))
	if m.msgs[before].Text != strings.Join(paste, "\n") {
		t.Fatal("the whole paste must be sent")
	}
}

func TestLongInputLineGrowsTheBox(t *testing.T) {
	m := newTestModel(t, 80, 30, false)
	typeText(m, strings.Repeat("word ", 40))
	if l := m.layout(); l.inputRows < 2 {
		t.Fatalf("a wrapped line must grow the box, rows=%d", l.inputRows)
	}
	checkFrame(t, m, "wrapped input")
}
