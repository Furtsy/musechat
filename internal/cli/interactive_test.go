package cli

import (
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/Furtsy/musechat/internal/accounts"
	"github.com/Furtsy/musechat/internal/chat"
	"github.com/Furtsy/musechat/internal/config"
	"github.com/Furtsy/musechat/internal/state"
	"github.com/Furtsy/musechat/internal/tui"
)

func TestSetStateDirReturnsSetenvError(t *testing.T) {
	if err := setStateDir("bad\x00path"); err == nil {
		t.Fatal("expected Setenv failure")
	}
}

func newTestUI(st *state.State) *tui.Model {
	m := tui.NewModel(tui.Options{Backend: &serviceBackend{st: st}, Profile: tui.DetectProfile()})
	m.SetSize(100, 30)
	return m
}

func TestAccountActionMarksStateChanged(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	st := state.Empty()
	st.AccessToken = "token"
	st.ViewerID = "viewer"
	st.Cookies = map[string]string{"hatch_sess": "session"}
	st.AccountID = "account-one"
	st.AccountName = "one"
	if err := state.Save(&st); err != nil {
		t.Fatal(err)
	}
	if _, err := accounts.SaveActive("one"); err != nil {
		t.Fatal(err)
	}

	backend := &serviceBackend{st: &st}
	out := backend.Command("account", []string{"switch", "1"})
	if out.Err != nil || !out.StateChanged || !out.Quit {
		t.Fatalf("switching an account must skip the stale state save: %#v", out)
	}
	if !strings.Contains(out.Message, "Restart `musechat`") {
		t.Fatalf("message = %q", out.Message)
	}
}

func TestAccountCommandsReportUsageAndUnknown(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	backend := &serviceBackend{st: &state.State{}}
	if out := backend.Command("account", []string{"switch"}); out.Err == nil || !strings.Contains(out.Err.Error(), "usage: /account switch") {
		t.Fatalf("switch without a target: %#v", out)
	}
	if out := backend.Command("account", []string{"remove"}); out.Err == nil {
		t.Fatalf("remove without a target: %#v", out)
	}
	if out := backend.Command("account", []string{"bogus"}); out.Err == nil {
		t.Fatalf("unknown subcommand: %#v", out)
	}
	if out := backend.Command("account", []string{"current"}); out.Err != nil || out.Lines[0] != "No active account." {
		t.Fatalf("current without a session: %#v", out)
	}
	if out := backend.Command("account", []string{"add"}); out.Exec == nil || out.Quit {
		t.Fatalf("add must hand the terminal to a child process: %#v", out)
	}
}

func TestStatusCommand(t *testing.T) {
	backend := &serviceBackend{st: &state.State{VMID: "vm-1", CurrentSession: "chat-1"}}
	out := backend.Command("status", nil)
	if len(out.Lines) != 3 || out.Lines[0] != "VM vm-1" || out.Lines[1] != "session chat-1" {
		t.Fatalf("status = %#v", out.Lines)
	}
}

func TestHeaderUsesAccountAndSelectedChat(t *testing.T) {
	st := &state.State{
		AccountName:    "Test User",
		CurrentSession: "chat-1",
		Sessions:       []state.Session{{SessionID: "chat-1", Title: "My research"}},
	}
	view := ansi.Strip(newTestUI(st).View())
	if !strings.Contains(view, "Test User") || !strings.Contains(view, "My research") {
		t.Fatalf("header = %q", view)
	}
	if strings.Contains(view, "demo") {
		t.Fatal("the real UI must not carry the demo label")
	}
}

func TestBackendCurrentFollowsState(t *testing.T) {
	st := &state.State{CurrentSession: "chat-1", Sessions: []state.Session{{SessionID: "chat-1", Title: "Old"}}}
	backend := &serviceBackend{st: st}
	if got := backend.Current(); got.ID != "chat-1" || got.Title != "Old" {
		t.Fatalf("current = %#v", got)
	}
	st.CurrentSession = "chat-2"
	st.Sessions = append(st.Sessions, state.Session{SessionID: "chat-2", Title: "New", UpdatedAt: "2026-01-15T10:00:00Z"})
	got := backend.Current()
	if got.Title != "New" || got.Updated.IsZero() {
		t.Fatalf("current after switch = %#v", got)
	}
	if backend.AccountLabel() != "Muse" {
		t.Fatalf("account label = %q", backend.AccountLabel())
	}
}

func TestParseTime(t *testing.T) {
	want := time.Date(2026, 1, 15, 10, 0, 0, 0, time.UTC)
	for _, value := range []string{"2026-01-15T10:00:00Z", "2026-01-15T10:00:00.000Z", "1768471200", "1768471200000"} {
		if got := parseTime(value); !got.Equal(want) {
			t.Errorf("parseTime(%q) = %v", value, got)
		}
	}
	if !parseTime("").IsZero() || !parseTime("soon").IsZero() {
		t.Error("garbage must parse to the zero time")
	}
}

// captureLarge is captureStdout for output bigger than a pipe buffer: it
// drains the pipe while fn runs.
func captureLarge(t *testing.T, fn func()) string {
	t.Helper()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	saved := os.Stdout
	os.Stdout = writer
	done := make(chan string)
	go func() {
		data, _ := io.ReadAll(reader)
		done <- string(data)
	}()
	defer func() { os.Stdout = saved }()
	fn()
	_ = writer.Close()
	os.Stdout = saved
	return <-done
}

func TestDemoSnapshotCommand(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")
	var code int
	var err error
	out := captureLarge(t, func() { code, err = run([]string{"demo", "--snapshot", "--width", "80", "--height", "24"}) })
	if err != nil || code != 0 {
		t.Fatalf("code=%d err=%v", code, err)
	}
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) != 24 {
		t.Fatalf("%d rows, want 24", len(lines))
	}
	for _, line := range lines {
		if ansi.StringWidth(line) > 80 {
			t.Fatalf("row too wide: %q", ansi.Strip(line))
		}
	}
	plain := ansi.Strip(out)
	for _, want := range []string{"demo", "Demo mode: sample data, nothing is sent to Muse", "Main chat"} {
		if !strings.Contains(plain, want) {
			t.Errorf("snapshot lacks %q", want)
		}
	}
	if !strings.Contains(out, "\x1b[38;2;") {
		t.Fatal("snapshot must force TrueColor")
	}
	entries, _ := os.ReadDir(os.Getenv("MUSE_STATE_DIR"))
	if len(entries) != 0 {
		t.Fatalf("demo wrote files: %v", entries)
	}
}

func TestDemoSnapshotDefaultsAndNoColor(t *testing.T) {
	var code int
	out := captureLarge(t, func() { code, _ = run([]string{"demo", "--snapshot", "--no-color"}) })
	if code != 0 || strings.Contains(out, "\x1b") {
		t.Fatalf("code=%d, escapes in plain snapshot", code)
	}
	if rows := strings.Count(out, "\n"); rows != snapshotHeight {
		t.Fatalf("default height: %d rows", rows)
	}
	if first := strings.SplitN(out, "\n", 2)[0]; ansi.StringWidth(first) > snapshotWidth {
		t.Fatalf("default width exceeded: %d", ansi.StringWidth(first))
	}
}

func TestDemoSnapshotRejectsBadSize(t *testing.T) {
	for _, args := range [][]string{
		{"demo", "--snapshot", "--width", "abc"},
		{"demo", "--snapshot", "--height", "3"},
		{"demo", "--snapshot", "--width", "9999"},
	} {
		code, err := run(args)
		if err == nil || code != exitUsage {
			t.Fatalf("%v: code=%d err=%v", args, code, err)
		}
	}
}

func TestDemoIsWiredEverywhere(t *testing.T) {
	if _, ok := commandTable()["demo"]; !ok {
		t.Fatal("demo missing from the command table")
	}
	if commandTable()["demo"].needsState {
		t.Fatal("demo must not load the state file")
	}
	for _, shell := range completionShells {
		script, _ := completionScript(shell)
		if !strings.Contains(script, "demo") || !strings.Contains(script, "snapshot") {
			t.Errorf("%s completion lacks demo or --snapshot", shell)
		}
	}
	if !strings.Contains(helpText(makePainter(false)), "demo") {
		t.Fatal("help lacks demo")
	}
}

func TestMessagesFromEvents(t *testing.T) {
	events := []chat.Event{
		{Role: "user", Text: " hi "},
		{Role: "assistant", Text: "hello", Raw: map[string]any{"created_at": "2026-01-15T10:00:00Z"}},
		{Role: "tool", Text: "ignored"},
		{Role: "assistant", Text: "   "},
	}
	got := messagesFromEvents(events)
	if len(got) != 2 || got[0].Role != tui.RoleUser || got[0].Text != "hi" || got[1].Role != tui.RoleMuse {
		t.Fatalf("messages = %#v", got)
	}
	if got[1].At.IsZero() || !got[0].At.IsZero() {
		t.Fatalf("times = %v %v", got[0].At, got[1].At)
	}
}

func TestTUIThemeOverridesTerminalBackground(t *testing.T) {
	backend := tui.NewDemoBackend(time.Now())
	dark := tuiOptions(backend, flags{cfg: config.Config{TUITheme: "dark"}}, true)
	if dark.Light {
		t.Fatal("tui_theme=dark must select the dark palette")
	}
	light := tuiOptions(backend, flags{cfg: config.Config{TUITheme: "light"}}, true)
	if !light.Light {
		t.Fatal("tui_theme=light must select the light palette")
	}
}

func TestTUIOptionsHonourHistoryConfig(t *testing.T) {
	backend := tui.NewDemoBackend(time.Now())
	on := tuiOptions(backend, flags{cfg: config.Config{}}, true)
	if on.NoHistory {
		t.Fatal("history must default on")
	}
	disabled := false
	off := tuiOptions(backend, flags{cfg: config.Config{TUIHistory: &disabled}}, true)
	if !off.NoHistory {
		t.Fatal("tui_history = false did not disable history")
	}
}
