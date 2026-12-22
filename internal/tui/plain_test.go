package tui

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
)

// plainFakeBackend is an in-memory Backend for the line-mode REPL tests.
type plainFakeBackend struct {
	chats       []ChatInfo
	current     ChatInfo
	msgs        []Message
	chatsErr    error
	openErr     error
	historyErr  error
	newChat     ChatInfo
	exported    string
	exportErr   error
	outcomes    map[string]Outcome
	commandCall []string
}

func (b *plainFakeBackend) AccountLabel() string { return "Fake account" }

func (b *plainFakeBackend) Current() ChatInfo { return b.current }

func (b *plainFakeBackend) Chats() ([]ChatInfo, error) {
	if b.chatsErr != nil {
		return nil, b.chatsErr
	}
	return append([]ChatInfo(nil), b.chats...), nil
}

func (b *plainFakeBackend) Open(target string) (ChatInfo, error) {
	if b.openErr != nil {
		return ChatInfo{}, b.openErr
	}
	if n, err := strconv.Atoi(target); err == nil && n > 0 && n <= len(b.chats) {
		b.current = b.chats[n-1]
		return b.current, nil
	}
	for _, chat := range b.chats {
		if chat.ID == target {
			b.current = chat
			return chat, nil
		}
	}
	return ChatInfo{}, errors.New("no chat found for " + target)
}

func (b *plainFakeBackend) History() ([]Message, error) {
	if b.historyErr != nil {
		return nil, b.historyErr
	}
	return append([]Message(nil), b.msgs...), nil
}

func (b *plainFakeBackend) NewChat() ChatInfo {
	if b.newChat.ID == "" {
		b.newChat = ChatInfo{ID: "fake-new", Title: "New chat"}
	}
	b.current = b.newChat
	b.chats = append([]ChatInfo{b.newChat}, b.chats...)
	return b.newChat
}

func (b *plainFakeBackend) Send(_ context.Context, _ string, _ func(string)) (string, error) {
	return "", nil
}

func (b *plainFakeBackend) Command(name string, args []string) Outcome {
	call := strings.TrimSpace(name + " " + strings.Join(args, " "))
	b.commandCall = append(b.commandCall, call)
	if out, ok := b.outcomes[call]; ok {
		return out
	}
	return Outcome{Lines: []string{"command " + call}}
}

func (b *plainFakeBackend) ExportChat() (string, error) {
	if b.exportErr != nil {
		return "", b.exportErr
	}
	return b.exported, nil
}

// backendWithoutExport hides the optional chatExporter capability.
type backendWithoutExport struct{ Backend }

func newPlainHarness(t *testing.T, be Backend) (*PlainREPL, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	var out, errOut bytes.Buffer
	repl := NewPlainREPL(be, &Theme{}, &out, &errOut)
	return repl, &out, &errOut
}

func TestParseSlash(t *testing.T) {
	cases := []struct {
		text string
		name string
		args []string
		ok   bool
	}{
		{"/find hello world", "find", []string{"hello", "world"}, true},
		{"  /copy  ", "copy", nil, true},
		{"/account switch 2", "account", []string{"switch", "2"}, true},
		{"/", "", nil, false},
		{"/   ", "", nil, false},
		{"hello", "", nil, false},
		{"?", "", nil, false},
		{"", "", nil, false},
	}
	for _, tc := range cases {
		name, args, ok := parseSlash(tc.text)
		if ok != tc.ok || name != tc.name || strings.Join(args, "\x00") != strings.Join(tc.args, "\x00") {
			t.Errorf("parseSlash(%q) = (%q, %q, %v), want (%q, %q, %v)", tc.text, name, args, ok, tc.name, tc.args, tc.ok)
		}
	}
}

func TestPlainREPLFind(t *testing.T) {
	be := &plainFakeBackend{msgs: []Message{
		{Role: RoleUser, Text: "where is the needle"},
		{Role: RoleMuse, Text: "the NEEDLE is here"},
		{Role: RoleInfo, Text: "needle in info is ignored"},
	}}
	repl, out, errOut := newPlainHarness(t, be)
	if repl.HandleSlash("/find needle") {
		t.Fatal("/find must not quit")
	}
	got := out.String()
	if !strings.Contains(got, "You:") || !strings.Contains(got, "Muse:") {
		t.Fatalf("find output = %q", got)
	}
	if strings.Contains(got, "info is ignored") {
		t.Fatalf("find searched a non-conversation message: %q", got)
	}
	if errOut.Len() != 0 {
		t.Fatalf("unexpected stderr %q", errOut.String())
	}

	out.Reset()
	repl.HandleSlash("/find nothing-here")
	if !strings.Contains(out.String(), "No matches for nothing-here.") {
		t.Fatalf("no-match output = %q", out.String())
	}

	out.Reset()
	errOut.Reset()
	repl.HandleSlash("/find")
	if !strings.Contains(errOut.String(), "usage: /find <text>") {
		t.Fatalf("usage error = %q", errOut.String())
	}
}

func TestPlainREPLCopyWithoutCodeBlock(t *testing.T) {
	be := &plainFakeBackend{msgs: []Message{
		{Role: RoleUser, Text: "hi"},
		{Role: RoleMuse, Text: "plain answer with no fence"},
	}}
	repl, out, errOut := newPlainHarness(t, be)
	if repl.HandleSlash("/copy") {
		t.Fatal("/copy must not quit")
	}
	got := out.String()
	if !strings.Contains(got, noCodeBlockNote) {
		t.Fatalf("copy output = %q", got)
	}
	if strings.Contains(got, "\x1b]52;") {
		t.Fatalf("no-code copy wrote a clipboard escape: %q", got)
	}
	if errOut.Len() != 0 {
		t.Fatalf("unexpected stderr %q", errOut.String())
	}
}

func TestPlainREPLCopyCodeBlockOnNonTTYDoesNotEmitOSC52(t *testing.T) {
	be := &plainFakeBackend{msgs: []Message{
		{Role: RoleMuse, Text: "```go\nfmt.Println(1)\n```"},
	}}
	repl, out, errOut := newPlainHarness(t, be)
	repl.HandleSlash("/copy")
	got := out.String()
	if strings.Contains(got, "\x1b]52;") {
		t.Fatalf("non-TTY copy wrote an OSC52 escape: %q", got)
	}
	if strings.Contains(got, copiedNote) {
		t.Fatalf("non-TTY copy claimed success: %q", got)
	}
	if !strings.Contains(errOut.String(), osc52UnavailableNote) {
		t.Fatalf("non-TTY copy error = %q", errOut.String())
	}

	be.msgs = []Message{{Role: RoleMuse, Text: "```text\n" + strings.Repeat("x", maxCopyBytes+1) + "\n```"}}
	out.Reset()
	errOut.Reset()
	repl.HandleSlash("/copy")
	if !strings.Contains(errOut.String(), codeTooLargeNote) {
		t.Fatalf("large copy error = %q", errOut.String())
	}
}

func TestPlainREPLCopyCodeBlockOnTTYEmitsOSC52(t *testing.T) {
	t.Setenv("TERM", "xterm-256color")
	be := &plainFakeBackend{msgs: []Message{
		{Role: RoleMuse, Text: "```go\nfmt.Println(1)\n```"},
	}}
	repl, out, errOut := newPlainHarness(t, be)
	repl.OutIsTTY = true
	repl.HandleSlash("/copy")
	got := out.String()
	if !strings.Contains(got, copiedNote) || !strings.Contains(got, "\x1b]52;c;") {
		t.Fatalf("terminal copy output = %q", got)
	}
	if errOut.Len() != 0 {
		t.Fatalf("unexpected stderr %q", errOut.String())
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("write failed") }

func TestPlainREPLCopyReportsWriteFailureWithoutSuccessNote(t *testing.T) {
	t.Setenv("TERM", "xterm-256color")
	be := &plainFakeBackend{msgs: []Message{
		{Role: RoleMuse, Text: "```go\nfmt.Println(1)\n```"},
	}}
	repl, _, errOut := newPlainHarness(t, be)
	repl.Out = failingWriter{}
	repl.OutIsTTY = true
	repl.HandleSlash("/copy")
	if !strings.Contains(errOut.String(), osc52UnavailableNote) {
		t.Fatalf("write failure error = %q", errOut.String())
	}
}

func TestPlainREPLExport(t *testing.T) {
	be := &plainFakeBackend{exported: "muse-export/chat.md"}
	repl, out, errOut := newPlainHarness(t, be)
	repl.HandleSlash("/export")
	if !strings.Contains(out.String(), "Exported to muse-export/chat.md") {
		t.Fatalf("export output = %q", out.String())
	}
	if errOut.Len() != 0 {
		t.Fatalf("unexpected stderr %q", errOut.String())
	}

	out.Reset()
	repl.HandleSlash("/export md")
	if !strings.Contains(out.String(), "Exported to muse-export/chat.md") || errOut.Len() != 0 {
		t.Fatalf("export with args output = %q, stderr = %q", out.String(), errOut.String())
	}

	be.exportErr = errors.New("disk full")
	out.Reset()
	repl.HandleSlash("/export")
	if !strings.Contains(errOut.String(), "disk full") {
		t.Fatalf("export error = %q", errOut.String())
	}

	noExport, out2, err2 := newPlainHarness(t, backendWithoutExport{be})
	out2.Reset()
	noExport.HandleSlash("/export")
	if !strings.Contains(err2.String(), noExportNote) {
		t.Fatalf("missing exporter error = %q (out=%q)", err2.String(), out2.String())
	}
}

func TestPlainREPLAccountAndStatusCommands(t *testing.T) {
	be := &plainFakeBackend{outcomes: map[string]Outcome{
		"status":           {Lines: []string{"VM vm-7", "session s-1"}},
		"account list":     {Lines: []string{"* 1. one", "  2. two"}},
		"account switch 1": {Quit: true, Message: "Switched to one."},
		"account remove 2": {Lines: []string{"Removed two"}},
		"account current":  {Err: errors.New("no active account")},
	}}
	repl, out, errOut := newPlainHarness(t, be)

	repl.HandleSlash("/status")
	if !strings.Contains(out.String(), "VM vm-7") {
		t.Fatalf("status output = %q", out.String())
	}

	out.Reset()
	repl.HandleSlash("/accounts")
	if !strings.Contains(out.String(), "* 1. one") || lastCommand(be) != "account list" {
		t.Fatalf("accounts output = %q, calls = %q", out.String(), be.commandCall)
	}

	out.Reset()
	repl.HandleSlash("/account")
	if lastCommand(be) != "account list" {
		t.Fatalf("/account call = %q", lastCommand(be))
	}

	out.Reset()
	if !repl.HandleSlash("/account switch 1") {
		t.Fatal("/account switch must quit")
	}
	if !strings.Contains(out.String(), "Switched to one.") || lastCommand(be) != "account switch 1" {
		t.Fatalf("switch output = %q, call = %q", out.String(), lastCommand(be))
	}

	out.Reset()
	if repl.HandleSlash("/account remove 2") {
		t.Fatal("/account remove must not quit")
	}
	if !strings.Contains(errOut.String(), "disabled when stdin is not a terminal") || lastCommand(be) != "account switch 1" {
		t.Fatalf("non-TTY remove output = %q, call = %q", errOut.String(), lastCommand(be))
	}

	out.Reset()
	errOut.Reset()
	repl.HandleSlash("/account current")
	if !strings.Contains(errOut.String(), "error: no active account") {
		t.Fatalf("account error = %q", errOut.String())
	}
}

func TestPlainREPLAccountDestructiveGuards(t *testing.T) {
	be := &plainFakeBackend{outcomes: map[string]Outcome{
		"account remove 2": {Lines: []string{"Removed two"}},
		"account add":      {Message: "should not run"},
	}}

	// Non-TTY: both add and remove are refused before touching the backend.
	repl, out, errOut := newPlainHarness(t, be)
	repl.HandleSlash("/account remove 2 --yes")
	if !strings.Contains(errOut.String(), "disabled when stdin is not a terminal") || len(be.commandCall) != 0 {
		t.Fatalf("non-TTY remove: stderr=%q calls=%v", errOut.String(), be.commandCall)
	}
	errOut.Reset()
	repl.HandleSlash("/account add")
	if !strings.Contains(errOut.String(), "requires an interactive terminal") || len(be.commandCall) != 0 {
		t.Fatalf("non-TTY add: stderr=%q calls=%v", errOut.String(), be.commandCall)
	}

	// TTY line-mode without --yes prints a confirmation hint and does nothing.
	repl.StdinIsTTY = true
	out.Reset()
	errOut.Reset()
	repl.HandleSlash("/account remove 2")
	if !strings.Contains(out.String(), "--yes") || len(be.commandCall) != 0 || errOut.Len() != 0 {
		t.Fatalf("unconfirmed TTY remove: out=%q stderr=%q calls=%v", out.String(), errOut.String(), be.commandCall)
	}

	// TTY with --yes runs the command and drops the flag from its arguments.
	out.Reset()
	repl.HandleSlash("/account remove 2 --yes")
	if !strings.Contains(out.String(), "Removed two") || lastCommand(be) != "account remove 2" {
		t.Fatalf("confirmed TTY remove: out=%q call=%q", out.String(), lastCommand(be))
	}
}

func TestPlainREPLAccountAddExecSuccessAndFailure(t *testing.T) {
	success := exec.Command(os.Args[0], "-test.run=^$")
	success.Stdout, success.Stderr = io.Discard, io.Discard
	be := &plainFakeBackend{outcomes: map[string]Outcome{
		"account add": {Exec: success, Message: "Account add complete."},
	}}
	repl, out, errOut := newPlainHarness(t, be)
	repl.StdinIsTTY = true
	if !repl.HandleSlash("/account add") {
		t.Fatal("/account add success must finish the line-mode REPL")
	}
	if !repl.StateChanged() {
		t.Fatal("/account add success must report a state change")
	}
	if !strings.Contains(out.String(), "Account add complete.") || errOut.Len() != 0 {
		t.Fatalf("add success out=%q err=%q", out.String(), errOut.String())
	}

	failing := exec.Command("musechat-definitely-missing-command")
	be2 := &plainFakeBackend{outcomes: map[string]Outcome{
		"account add": {Exec: failing, Message: "should not print"},
	}}
	repl2, out2, errOut2 := newPlainHarness(t, be2)
	repl2.StdinIsTTY = true
	if repl2.HandleSlash("/account add") {
		t.Fatal("/account add failure must not quit the REPL")
	}
	if repl2.StateChanged() {
		t.Fatal("/account add failure must not mark state changed")
	}
	if strings.Contains(out2.String(), "should not print") {
		t.Fatalf("failed exec printed success message: %q", out2.String())
	}
	if !strings.Contains(errOut2.String(), "error:") {
		t.Fatalf("failed exec error = %q", errOut2.String())
	}
}

func TestPlainREPLHistorySanitisesTerminalEscapes(t *testing.T) {
	be := &plainFakeBackend{msgs: []Message{
		{Role: RoleUser, Text: "hello \x1b[31mred\x1b[0m"},
		{Role: RoleMuse, Text: "answer \x1b]52;c;evil\x07"},
	}}
	repl, out, errOut := newPlainHarness(t, be)
	repl.HandleSlash("/history")
	got := out.String()
	if strings.Contains(got, "\x1b") || strings.Contains(got, "\x07") {
		t.Fatalf("history kept terminal escapes: %q", got)
	}
	if !strings.Contains(got, "hello ") || !strings.Contains(got, "answer ") {
		t.Fatalf("history output = %q", got)
	}
	if errOut.Len() != 0 {
		t.Fatalf("unexpected stderr %q", errOut.String())
	}
}

func lastCommand(be *plainFakeBackend) string {
	if len(be.commandCall) == 0 {
		return ""
	}
	return be.commandCall[len(be.commandCall)-1]
}

func TestPlainREPLHelpAndUnknownCommand(t *testing.T) {
	be := &plainFakeBackend{}
	repl, out, errOut := newPlainHarness(t, be)

	repl.HandleSlash("/help")
	for _, c := range SlashCommands {
		if !strings.Contains(out.String(), c.Name) {
			t.Errorf("plain /help lacks %s", c.Name)
		}
	}
	if errOut.Len() != 0 {
		t.Fatalf("unexpected stderr %q", errOut.String())
	}

	out.Reset()
	repl.HandleSlash("/")
	if !strings.Contains(out.String(), "/find") {
		t.Fatalf("/ must show help, got %q", out.String())
	}

	out.Reset()
	if repl.HandleSlash("/bogus arg") {
		t.Fatal("unknown command must not quit")
	}
	if !strings.Contains(out.String(), "Unknown command /bogus. Try /help.") {
		t.Fatalf("unknown output = %q", out.String())
	}
	if errOut.Len() != 0 {
		t.Fatalf("unknown command wrote to stderr: %q", errOut.String())
	}
}

func TestPlainREPLBasicCommands(t *testing.T) {
	be := &plainFakeBackend{
		chats: []ChatInfo{
			{ID: "s-1", Title: "First"},
			{ID: "s-2", Title: "Second"},
		},
		current: ChatInfo{ID: "s-1", Title: "First"},
		msgs: []Message{
			{Role: RoleUser, Text: "question"},
			{Role: RoleMuse, Text: "answer"},
		},
	}
	repl, out, errOut := newPlainHarness(t, be)

	repl.HandleSlash("/new")
	if !strings.Contains(out.String(), "Started a new chat (New chat).") {
		t.Fatalf("new output = %q", out.String())
	}

	out.Reset()
	repl.HandleSlash("/chats")
	if !strings.Contains(out.String(), "First") || !strings.Contains(out.String(), "Second") {
		t.Fatalf("chats output = %q", out.String())
	}

	out.Reset()
	repl.HandleSlash("/open s-2")
	if !strings.Contains(out.String(), "Opened Second.") {
		t.Fatalf("open output = %q", out.String())
	}

	out.Reset()
	repl.HandleSlash("/open")
	if !strings.Contains(errOut.String(), usageOpen) {
		t.Fatalf("open usage error = %q", errOut.String())
	}

	out.Reset()
	errOut.Reset()
	repl.HandleSlash("/history")
	if !strings.Contains(out.String(), "You: question") || !strings.Contains(out.String(), "Muse: answer") {
		t.Fatalf("history output = %q", out.String())
	}

	if !repl.HandleSlash("/exit") || !repl.HandleSlash("/quit") {
		t.Fatal("/exit and /quit must quit")
	}
}
