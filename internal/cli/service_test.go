package cli

import (
	"bufio"
	"context"
	"errors"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Furtsy/musechat/internal/agent"
	"github.com/Furtsy/musechat/internal/chat"
	"github.com/Furtsy/musechat/internal/chat/chattest"
	"github.com/Furtsy/musechat/internal/hatch"
	"github.com/Furtsy/musechat/internal/httpx"
	"github.com/Furtsy/musechat/internal/state"
	"github.com/Furtsy/musechat/internal/tui"
)

func mockSessions() []any {
	return []any{
		map[string]any{"session_id": "s-old", "title": "Old chat", "updated_at": "2026-01-01T00:00:00Z"},
		map[string]any{"session_id": "s-new", "title": "New chat", "updated_at": "2026-02-01T00:00:00Z"},
	}
}

// newMockService connects a chat.Service to an in-process fake Muse VM.
func newMockService(t *testing.T, options chattest.Options) (*state.State, *chat.Service) {
	t.Helper()
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	mock := chattest.Start(t, options)
	st := &state.State{Cookies: map[string]string{}}
	client := hatch.NewWithURL(st, httpx.New(nil, ""), mock.URL(), 5*time.Second, nil)
	if err := client.Connect(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	service := chat.New(client, st, 5*time.Second, nil)
	service.PollInterval = 20 * time.Millisecond
	return st, service
}

func newLineReader(text string) *bufio.Reader { return bufio.NewReader(strings.NewReader(text)) }

func listenLoopback(t *testing.T) net.Listener {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	return ln
}

// withStdin makes text the process stdin for the duration of the test.
func withStdin(t *testing.T, text string) {
	t.Helper()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writer.WriteString(text); err != nil {
		t.Fatal(err)
	}
	_ = writer.Close()
	original := os.Stdin
	os.Stdin = reader
	t.Cleanup(func() { os.Stdin = original; _ = reader.Close() })
}

func TestPlainREPLAnswersPromptAndStopsOnExit(t *testing.T) {
	st, service := newMockService(t, chattest.Options{Sessions: mockSessions()})
	withStdin(t, "\n?\nhello mock\n/exit\nnever reached\n")
	var err error
	out := captureLarge(t, func() { err = runPlainREPL(st, service, makePainter(false)) })
	if err != nil && !errors.Is(err, errSkipSave) && !errors.Is(err, errStateChanged) {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Hello from mock") || strings.Contains(out, "never reached") {
		t.Fatalf("out=%q", out)
	}
}

func TestPlainREPLSlashCommands(t *testing.T) {
	st, service := newMockService(t, chattest.Options{Sessions: mockSessions()})
	st.VMID = "vm-7"
	withStdin(t, "/\n/help\n/status\n/new\n/chats\n/open 1\n/history\n/bogus\n/ \n/quit\n")
	var err error
	var stderr string
	out := captureLarge(t, func() {
		stderr = captureStderr(t, func() { err = runPlainREPL(st, service, makePainter(false)) })
	})
	if err != nil && !errors.Is(err, errSkipSave) && !errors.Is(err, errStateChanged) {
		t.Fatal(err)
	}
	for _, want := range []string{"VM vm-7", "Started a new chat", "New chat", "Opened", "Unknown command /bogus"} {
		if !strings.Contains(out, want) {
			t.Errorf("output is missing %q:\n%s", want, out)
		}
	}
	if stderr != "" {
		t.Errorf("unexpected stderr %q", stderr)
	}
}

func TestPlainREPLOpenWithoutTargetPrintsUsage(t *testing.T) {
	st, service := newMockService(t, chattest.Options{})
	withStdin(t, "/open\n/open nope-nothing\n")
	stderr := captureStderr(t, func() {
		_ = captureLarge(t, func() { _ = runPlainREPL(st, service, makePainter(false)) })
	})
	if !strings.Contains(stderr, "usage: /open <number|session-id>") || !strings.Contains(stderr, "error:") {
		t.Fatalf("stderr=%q", stderr)
	}
}

func TestPlainSendReportsFailureOnStderr(t *testing.T) {
	st, service := newMockService(t, chattest.Options{FailStream: true})
	var stderr string
	_ = captureLarge(t, func() {
		stderr = captureStderr(t, func() {
			plainSend("hi", st, service, makePainter(false), tui.New(false, false))
		})
	})
	if !strings.Contains(stderr, "error:") {
		t.Fatalf("stderr=%q", stderr)
	}
}

func TestReplUsesPlainLoopWhenStdinIsNotATerminal(t *testing.T) {
	st, service := newMockService(t, chattest.Options{})
	withStdin(t, "/status\n")
	var err error
	out := captureLarge(t, func() { err = repl(st, flags{}, service, makePainter(false)) })
	if err != nil && !errors.Is(err, errSkipSave) && !errors.Is(err, errStateChanged) {
		t.Fatalf("err=%v out=%q", err, out)
	}
	if !strings.Contains(out, "VM ?") {
		t.Fatalf("out=%q", out)
	}
}

// outcomeBackendStub embeds no real Backend: only Command is called by the
// slash-command paths under test.
type outcomeBackendStub struct {
	tui.Backend
	out tui.Outcome
}

func (b outcomeBackendStub) Command(string, []string) tui.Outcome { return b.out }

func TestPlainREPLExitSelectsStateChangedOrSkipSave(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	var out, errOut strings.Builder
	switched := tui.NewPlainREPL(outcomeBackendStub{out: tui.Outcome{Quit: true, StateChanged: true, Message: "Switched"}}, &tui.Theme{}, &out, &errOut)
	if !switched.HandleSlash("/account switch 1") {
		t.Fatal("/account switch must quit the plain REPL")
	}
	if err := plainREPLExit(switched); !errors.Is(err, errStateChanged) {
		t.Fatalf("state-changing exit = %v, want errStateChanged", err)
	}
	plain := tui.NewPlainREPL(outcomeBackendStub{out: tui.Outcome{Quit: true, Message: "bye"}}, &tui.Theme{}, &out, &errOut)
	plain.HandleSlash("/status")
	if err := plainREPLExit(plain); !errors.Is(err, errSkipSave) {
		t.Fatalf("plain exit = %v, want errSkipSave", err)
	}
}

func TestServiceBackendChatsOpenHistoryAndNewChat(t *testing.T) {
	st, service := newMockService(t, chattest.Options{
		Sessions: mockSessions(),
		StaticHistory: []any{
			map[string]any{"message_id": "u1", "event_name": "message.user", "display_text": "question"},
			map[string]any{"message_id": "a1", "event_name": "message.assistant", "display_text": "answer"},
		},
	})
	b := &serviceBackend{st: st, service: service}
	chats, err := b.Chats()
	if err != nil || len(chats) != 2 || chats[0].ID != "s-new" {
		t.Fatalf("chats=%#v err=%v", chats, err)
	}
	opened, err := b.Open("s-old")
	if err != nil || opened.ID != "s-old" || st.CurrentSession != "s-old" {
		t.Fatalf("opened=%#v err=%v current=%q", opened, err, st.CurrentSession)
	}
	if _, err := b.Open("does-not-exist"); err == nil {
		t.Fatal("opening an unknown chat succeeded")
	}
	messages, err := b.History()
	if err != nil || len(messages) != 2 || messages[1].Text != "answer" {
		t.Fatalf("messages=%#v err=%v", messages, err)
	}
	if fresh := b.NewChat(); fresh.ID == "" || fresh.ID == "s-old" {
		t.Fatalf("new chat = %#v", fresh)
	}
}

func TestServiceBackendSendReturnsReply(t *testing.T) {
	st, service := newMockService(t, chattest.Options{})
	b := &serviceBackend{st: st, service: service}
	var partials int
	reply, err := b.Send(context.Background(), "hello mock", func(string) { partials++ })
	if err != nil || reply != "Hello from mock" {
		t.Fatalf("reply=%q err=%v", reply, err)
	}
}

func TestServiceBackendSendPropagatesFailure(t *testing.T) {
	st, service := newMockService(t, chattest.Options{FailStream: true})
	b := &serviceBackend{st: st, service: service}
	if _, err := b.Send(context.Background(), "hi", nil); err == nil {
		t.Fatal("failed stream was reported as success")
	}
}

func TestServiceAskerStreamsOnlyGrowth(t *testing.T) {
	st, service := newMockService(t, chattest.Options{})
	st.CurrentSession = "user-chat"
	asker := &serviceAsker{service: service, st: st}
	var got strings.Builder
	text, _, err := asker.Ask(context.Background(), "hello mock", "", func(delta string) { got.WriteString(delta) })
	if err != nil || text != "Hello from mock" {
		t.Fatalf("text=%q err=%v", text, err)
	}
	if got.String() != "" && got.String() != text {
		t.Fatalf("streamed %q, want the reply once", got.String())
	}
	if st.CurrentSession != "user-chat" {
		t.Fatalf("serve moved the current chat to %q", st.CurrentSession)
	}
}

func TestMCPBackendChatsHonoursLimit(t *testing.T) {
	st, service := newMockService(t, chattest.Options{Sessions: mockSessions()})
	b := &mcpBackend{service: service, sender: service, st: st}
	chats, err := b.Chats(context.Background(), 1)
	if err != nil || len(chats) != 1 || chats[0].ID != "s-new" || chats[0].Title != "New chat" {
		t.Fatalf("chats=%#v err=%v", chats, err)
	}
	all, err := b.Chats(context.Background(), 0)
	if err != nil || len(all) != 2 {
		t.Fatalf("all=%#v err=%v", all, err)
	}
}

func TestBackendAccountCurrentAndRemoveOutcomes(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	b := &serviceBackend{st: &state.State{}}
	if out := b.Command("account", []string{"current"}); out.Err != nil || len(out.Lines) != 1 || out.Lines[0] != "No active account." {
		t.Fatalf("logged out current: %#v", out)
	}
	if out := b.Command("account", []string{"remove", "7"}); out.Err == nil {
		t.Fatalf("removing a missing account succeeded: %#v", out)
	}
	if out := b.Command("account", []string{"remove"}); out.Err == nil || !strings.Contains(out.Err.Error(), "usage: /account remove") {
		t.Fatalf("remove without target: %#v", out)
	}
	st := freshLogin(t, "viewer-a", "cookie-a")
	if err := state.Save(&st); err != nil {
		t.Fatal(err)
	}
	b = &serviceBackend{st: &st}
	if out := b.Command("account", []string{"current"}); out.Err != nil || len(out.Lines) != 1 || out.Lines[0] == "" {
		t.Fatalf("logged in current: %#v", out)
	}
	if out := b.Command("account", []string{"remove", "1"}); out.Err != nil || !out.Quit || !out.StateChanged {
		t.Fatalf("removing the active account must quit: %#v", out)
	}
}

func TestShortAccountAndLabel(t *testing.T) {
	if shortAccount("abc") != "abc" || shortAccount("0123456789") != "01234567" {
		t.Fatal("shortAccount did not cap at 8 bytes")
	}
	if got := accountLabel(&state.State{ViewerID: "0123456789"}); got != "Muse 01234567" {
		t.Fatalf("label=%q", got)
	}
	if got := accountLabel(&state.State{AccountName: "Ada", ViewerID: "x"}); got != "Ada" {
		t.Fatalf("label=%q", got)
	}
}

func TestPrintEventsRendersRolesAndSkipsBlank(t *testing.T) {
	out := captureStdout(t, func() {
		printEvents([]chat.Event{
			{Role: "user", Text: "hi"},
			{Role: "assistant", Text: " hello \n"},
			{Role: "", Text: "note"},
			{Role: "user", Text: "   "},
		}, makePainter(false))
	})
	want := "you: hi\nmuse: hello\nevent: note\n"
	if out != want {
		t.Fatalf("out=%q want %q", out, want)
	}
	if empty := captureStdout(t, func() { printEvents(nil, makePainter(false)) }); empty != "(empty chat)\n" {
		t.Fatalf("empty=%q", empty)
	}
}

func TestTimestampFormatsKnownAndHidesUnknown(t *testing.T) {
	if timestamp("garbage") != "" {
		t.Fatal("unparseable time must print as empty")
	}
	if got := timestamp("2026-01-15T10:00:00Z"); !strings.HasPrefix(got, "2026-01-1") {
		t.Fatalf("timestamp=%q", got)
	}
}

func TestMakeLoggerHidesVerboseUnlessAsked(t *testing.T) {
	quiet := captureStderr(t, func() {
		log := makeLogger(flags{bools: map[string]bool{}}, makePainter(false))
		log("hidden", "verbose")
		log("shown", "info")
	})
	if strings.Contains(quiet, "hidden") || !strings.Contains(quiet, "shown\n") {
		t.Fatalf("quiet=%q", quiet)
	}
	loud := captureStderr(t, func() {
		log := makeLogger(flags{bools: map[string]bool{"verbose": true}}, makePainter(false))
		log("detail", "verbose")
	})
	if !strings.Contains(loud, "· detail") {
		t.Fatalf("loud=%q", loud)
	}
}

func TestPrintJSONLineIsCompact(t *testing.T) {
	out := captureStdout(t, func() { printJSONLine(map[string]int{"a": 1}) })
	if out != "{\"a\":1}\n" {
		t.Fatalf("out=%q", out)
	}
}

func TestPrintResultFallsBackToTextWithoutJSON(t *testing.T) {
	text := captureStdout(t, func() {
		printResult(flags{bools: map[string]bool{}}, map[string]int{"a": 1}, "hello %s\n", "x")
	})
	if text != "hello x\n" {
		t.Fatalf("text=%q", text)
	}
}

func TestAskLineReadsTrimmedLineAndReportsEOF(t *testing.T) {
	saved := stdinReader
	t.Cleanup(func() { stdinReader = saved })
	stdinReader = newLineReader("  answer \nlast")
	var got string
	var err error
	stderr := captureStderr(t, func() { got, err = askLine("q? ") })
	if err != nil || got != "answer" || stderr != "q? " {
		t.Fatalf("got=%q err=%v stderr=%q", got, err, stderr)
	}
	if got, err = askLine(""); err != nil || got != "last" {
		t.Fatalf("unterminated last line: %q %v", got, err)
	}
	if _, err = askLine(""); err == nil {
		t.Fatal("EOF was not reported")
	}
}

func TestAskSecretFallsBackToLineWhenStdinIsNotATerminal(t *testing.T) {
	saved := stdinReader
	t.Cleanup(func() { stdinReader = saved })
	stdinReader = newLineReader("hunter2\n")
	withStdin(t, "")
	var got string
	var err error
	_ = captureStderr(t, func() { got, err = askSecret("pw: ") })
	if err != nil || got != "hunter2" {
		t.Fatalf("got=%q err=%v", got, err)
	}
}

func TestHighlightMarksTermsOnlyWithColor(t *testing.T) {
	plain := highlight("say Hello there", []string{"hello"}, makePainter(false))
	if plain != "say Hello there" {
		t.Fatalf("plain=%q", plain)
	}
	colored := highlight("say Hello there, hello", []string{"hello"}, painter{enabled: true, accent: "\x1b[36m"})
	if strings.Count(colored, colors["yellow"]) != 2 || !strings.Contains(colored, colors["yellow"]+"Hello"+colors["reset"]) {
		t.Fatalf("colored=%q", colored)
	}
}

func TestWantRawWhenStdoutIsNotATerminal(t *testing.T) {
	if !wantRaw(flags{bools: map[string]bool{}}) {
		t.Fatal("piped stdout must print the raw reply")
	}
	if !wantRaw(flags{bools: map[string]bool{"raw": true}}) {
		t.Fatal("--raw must print the raw reply")
	}
}

func TestAnnounceServeWarnsAndShowsGeneratedKeyOnce(t *testing.T) {
	ln := listenLoopback(t)
	const strong = "sk-test-" + "0123456789abcdef"
	out := captureStderr(t, func() { announceServe(ln, strong, true, true) })
	for _, want := range []string{"/v1 (model id: muse)", "API key (shown once): " + strong, "WARNING: --insecure-bind-any"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in %q", want, out)
		}
	}
	out = captureStderr(t, func() { announceServe(ln, strong, false, false) })
	if strings.Contains(out, strong) || strings.Contains(out, "WARNING") {
		t.Fatalf("given key must not be echoed: %q", out)
	}
	out = captureStderr(t, func() { announceServe(ln, "short", false, false) })
	if !strings.Contains(out, "shorter than 16 characters") {
		t.Fatalf("weak key warning missing: %q", out)
	}
}

func TestServeKeyGeneratesWhenNotGiven(t *testing.T) {
	t.Setenv(APIKeyEnv, "")
	empty := flags{values: map[string]string{}, bools: map[string]bool{}}
	key, generated, err := resolveAPIKey(empty)
	if err != nil || !generated || key == "" {
		t.Fatalf("key=%q generated=%v err=%v", key, generated, err)
	}
	given := flags{values: map[string]string{"api-key": "mine"}, bools: map[string]bool{}}
	if key, generated, _ := resolveAPIKey(given); key != "mine" || generated {
		t.Fatalf("key=%q generated=%v", key, generated)
	}
}

func TestAgentSinksWriteHumanTextToStdoutUnlessJSON(t *testing.T) {
	event := agent.Event{Type: agent.EvDone, Text: "finished"}
	human := captureStdout(t, func() {
		agentSinks(flags{bools: map[string]bool{}}, makePainter(false))(event)
	})
	if !strings.Contains(human, "finished") {
		t.Fatalf("human=%q", human)
	}
	var machine string
	stderr := captureStderr(t, func() {
		machine = captureStdout(t, func() {
			agentSinks(flags{bools: map[string]bool{"json": true}}, makePainter(false))(event)
		})
	})
	if !strings.HasPrefix(strings.TrimSpace(machine), "{") || !strings.Contains(stderr, "finished") {
		t.Fatalf("stdout=%q stderr=%q", machine, stderr)
	}
}

func TestCookieInputFromFlagsReadsFileStdinAndFlag(t *testing.T) {
	file := t.TempDir() + "/cookies.txt"
	if err := os.WriteFile(file, []byte("from-file"), 0o600); err != nil {
		t.Fatal(err)
	}
	f := flags{values: map[string]string{"cookies-file": file}, bools: map[string]bool{}}
	if got, err := cookieInputFromFlags(f); err != nil || got != "from-file" {
		t.Fatalf("got=%q err=%v", got, err)
	}
	f = flags{values: map[string]string{"cookie": "inline", "cookies-file": file}, bools: map[string]bool{}}
	if got, _ := cookieInputFromFlags(f); got != "inline" {
		t.Fatalf("--cookie must win over the file, got %q", got)
	}
	f = flags{values: map[string]string{"cookies-file": file + ".missing"}, bools: map[string]bool{}}
	if _, err := cookieInputFromFlags(f); err == nil {
		t.Fatal("missing cookies file was accepted")
	}
	withStdin(t, "from-stdin")
	f = flags{values: map[string]string{}, bools: map[string]bool{"cookie-stdin": true}}
	if got, err := cookieInputFromFlags(f); err != nil || got != "from-stdin" {
		t.Fatalf("got=%q err=%v", got, err)
	}
}

func TestContactAndRegionFromFlags(t *testing.T) {
	f := flags{values: map[string]string{"phone": "+100"}, bools: map[string]bool{}}
	if contactFromFlags(f, []string{"a@b.c"}) != "+100" {
		t.Fatal("--phone must win over a positional contact")
	}
	if contactFromFlags(flags{values: map[string]string{}}, []string{"a@b.c"}) != "a@b.c" {
		t.Fatal("positional contact ignored")
	}
	t.Setenv("MUSE_REGION", "eu")
	if loginRegion(flags{values: map[string]string{}}) != "eu" {
		t.Fatal("MUSE_REGION ignored")
	}
	if loginRegion(flags{values: map[string]string{"region": "us"}}) != "us" {
		t.Fatal("--region must win over the environment")
	}
}

func TestChooseSignInMethodHandlesOtpChoiceAndUnknownChoice(t *testing.T) {
	saved := stdinReader
	t.Cleanup(func() { stdinReader = saved })
	st := state.Empty()
	f := flags{values: map[string]string{}, bools: map[string]bool{}}
	stdinReader = newLineReader("2\n")
	var handled bool
	var err error
	_ = captureStderr(t, func() { handled, err = chooseSignInMethod(&st, f, makePainter(false), func(string, string) {}) })
	if handled || err != nil {
		t.Fatalf("choice 2 must fall through to the code flow: handled=%v err=%v", handled, err)
	}
	stdinReader = newLineReader("9\n")
	_ = captureStderr(t, func() { handled, err = chooseSignInMethod(&st, f, makePainter(false), func(string, string) {}) })
	if code, _ := classify(err); !handled || code != exitUsage {
		t.Fatalf("unknown choice: handled=%v err=%v", handled, err)
	}
	stdinReader = newLineReader("")
	_ = captureStderr(t, func() { _, err = chooseSignInMethod(&st, f, makePainter(false), func(string, string) {}) })
	if err == nil {
		t.Fatal("EOF at the menu was not an error")
	}
}

func TestWithConnectionRejectsBadTimeoutBeforeDialing(t *testing.T) {
	st := state.Empty()
	f := flags{values: map[string]string{"timeout": "0"}, bools: map[string]bool{}}
	called := false
	err := withConnection(&st, f, func(string, string) {}, func(*hatch.Client, *chat.Service) error {
		called = true
		return nil
	})
	if called || err == nil {
		t.Fatalf("called=%v err=%v", called, err)
	}
}

func TestSaveAfterSkipsSaveForSentinelsAndPropagatesErrors(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	st := state.Empty()
	boom := errors.New("boom")
	if err := saveAfter(&st, boom); !errors.Is(err, boom) {
		t.Fatalf("err=%v", err)
	}
	if _, err := os.Stat(state.Path()); err != nil {
		t.Fatalf("state was not saved after failure: %v", err)
	}
	if err := os.Remove(state.Path()); err != nil {
		t.Fatal(err)
	}
	if err := saveAfter(&st, errStateChanged); err != nil {
		t.Fatalf("err=%v", err)
	}
	if _, err := os.Stat(state.Path()); !os.IsNotExist(err) {
		t.Fatalf("state was written despite a sentinel error (stat err=%v)", err)
	}
	if err := saveAfter(&st, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(state.Path()); err != nil {
		t.Fatalf("state was not saved after success: %v", err)
	}
}
