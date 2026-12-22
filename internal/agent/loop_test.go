package agent

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

type scripted struct {
	replies []string
	sent    []string
	onSend  func(i int)
}

func (s *scripted) Send(ctx context.Context, prompt string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	s.sent = append(s.sent, prompt)
	if s.onSend != nil {
		s.onSend(len(s.sent))
	}
	if len(s.sent) > len(s.replies) {
		return "", errors.New("script exhausted")
	}
	return s.replies[len(s.sent)-1], nil
}

func act(body string) string { return "Working on it.\n" + block(body) }

func approver(answers string, interactive bool) *Approver {
	return &Approver{In: bufio.NewReader(strings.NewReader(answers)), Out: io.Discard, Interactive: interactive}
}

func baseConfig(tl *Tools, m Messenger, ap *Approver) (Config, *[]Event) {
	var events []Event
	return Config{Task: "fix the bug", Tools: tl, Messenger: m, Approver: ap, Emit: func(e Event) { events = append(events, e) }}, &events
}

func TestEndToEndReadReplaceTestDone(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go toolchain not on PATH")
	}
	tl := newTestTools(t)
	put(t, tl, "go.mod", "module example.com/demo\n\ngo 1.20\n")
	put(t, tl, "add.go", "package demo\n\nfunc Add(a, b int) int { return a - b }\n")
	put(t, tl, "add_test.go", "package demo\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {\n\tif Add(2, 3) != 5 {\n\t\tt.Fatal(\"bad\")\n\t}\n}\n")
	m := &scripted{replies: []string{
		act(`{"tool":"read_file","path":"add.go"}`),
		act(`{"tool":"replace","path":"add.go","old":"a - b","new":"a + b"}`),
		act(`{"tool":"run","command":"go test -count=1 ./..."}`),
		act(`{"tool":"done","summary":"fixed Add"}`),
	}}
	cfg, events := baseConfig(tl, m, approver("y\ny\n", true))
	res, err := Run(t.Context(), cfg)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(tl.SB.Root, "add.go")); !strings.Contains(string(got), "a + b") {
		t.Fatalf("file not fixed: %s", got)
	}
	if len(res.Files) != 1 || res.Files[0] != "add.go" || len(res.Commands) != 1 || res.Summary != "fixed Add" || res.Steps != 4 {
		t.Fatalf("result: %+v", res)
	}
	if len(res.Backups) != 1 {
		t.Errorf("want one backup line: %v", res.Backups)
	}
	first := m.sent[0]
	for _, want := range []string{"muse-action", "fix the bug", "WORKSPACE", "add.go", "never claim", "Never claim"} {
		if want == "never claim" {
			continue
		}
		if !strings.Contains(first, want) {
			t.Errorf("first message lacks %q", want)
		}
	}
	if !strings.Contains(m.sent[1], "func Add") {
		t.Errorf("file content not sent back: %q", m.sent[1])
	}
	if !strings.Contains(m.sent[3], "exit code 0") || !strings.Contains(m.sent[3], "ok") {
		t.Errorf("test output not sent back: %q", m.sent[3])
	}
	kinds := map[string]bool{}
	for _, e := range *events {
		kinds[e.Type] = true
	}
	for _, k := range []string{EvStart, EvMessage, EvTool, EvDiff, EvDecision, EvApplied, EvCommand, EvDone} {
		if !kinds[k] {
			t.Errorf("missing %s event", k)
		}
	}
}

func TestDenialsWhenNotInteractive(t *testing.T) {
	tl := newTestTools(t)
	path := put(t, tl, "f.txt", "orig\n")
	m := &scripted{replies: []string{
		act(`{"tool":"write_file","path":"f.txt","content":"changed\n"}`),
		act(`{"tool":"run","command":"echo pwned > pwned.txt"}`),
		act(`{"tool":"done","summary":"gave up"}`),
	}}
	cfg, _ := baseConfig(tl, m, approver("y\ny\ny\n", false))
	res, err := Run(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); string(got) != "orig\n" {
		t.Errorf("write was applied without approval: %q", got)
	}
	if _, err := os.Stat(filepath.Join(tl.SB.Root, "pwned.txt")); err == nil {
		t.Error("command ran without approval")
	}
	if len(res.Files) != 0 || len(res.Commands) != 0 {
		t.Errorf("%+v", res)
	}
	if !strings.Contains(m.sent[1], "denied") || !strings.Contains(m.sent[2], "denied") {
		t.Errorf("model must be told about denials: %q / %q", m.sent[1], m.sent[2])
	}
}

func TestAutoEditsApplyButCommandsStillDenied(t *testing.T) {
	tl := newTestTools(t)
	path := put(t, tl, "f.txt", "orig\n")
	m := &scripted{replies: []string{
		act(`{"tool":"write_file","path":"f.txt","content":"changed\n"}`),
		act(`{"tool":"run","command":"echo hi"}`),
		act(`{"tool":"done","summary":"s"}`),
	}}
	ap := approver("", false)
	ap.AutoEdits = true
	cfg, _ := baseConfig(tl, m, ap)
	res, err := Run(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); string(got) != "changed\n" {
		t.Errorf("--auto-edits should apply: %q", got)
	}
	if len(res.Commands) != 0 {
		t.Error("commands must stay denied non-interactively")
	}
}

func TestDryRunTouchesNothing(t *testing.T) {
	tl := newTestTools(t)
	path := put(t, tl, "f.txt", "orig\n")
	m := &scripted{replies: []string{
		act(`{"tool":"read_file","path":"f.txt"}`),
		act(`{"tool":"write_file","path":"f.txt","content":"changed\n"}`),
		act(`{"tool":"write_file","path":"new.txt","content":"x"}`),
		act(`{"tool":"run","command":"echo x > ran.txt"}`),
		act(`{"tool":"done","summary":"s"}`),
	}}
	ap := approver("y\ny\ny\ny\n", true)
	ap.AutoEdits = true
	cfg, events := baseConfig(tl, m, ap)
	cfg.DryRun = true
	res, err := Run(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); string(got) != "orig\n" {
		t.Errorf("dry-run wrote: %q", got)
	}
	for _, name := range []string{"new.txt", "ran.txt"} {
		if _, err := os.Stat(filepath.Join(tl.SB.Root, name)); err == nil {
			t.Errorf("dry-run created %s", name)
		}
	}
	if _, err := os.Stat(tl.BackupDir); err == nil {
		t.Error("dry-run created backups")
	}
	if !strings.Contains(m.sent[1], "orig") {
		t.Error("dry-run must still execute reads")
	}
	if len(res.Files) != 0 || len(res.Commands) != 0 {
		t.Errorf("%+v", res)
	}
	diffs := 0
	for _, e := range *events {
		if e.Type == EvDiff {
			diffs++
		}
	}
	if diffs != 2 {
		t.Errorf("dry-run should still show %d diffs, got %d", 2, diffs)
	}
}

func TestQuitStopsLoopWithInterruptError(t *testing.T) {
	tl := newTestTools(t)
	put(t, tl, "f.txt", "orig\n")
	m := &scripted{replies: []string{act(`{"tool":"write_file","path":"f.txt","content":"x"}`), act(`{"tool":"done","summary":"s"}`)}}
	cfg, _ := baseConfig(tl, m, approver("q\n", true))
	_, err := Run(t.Context(), cfg)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("want a cancellation error, got %v", err)
	}
	if len(m.sent) != 1 {
		t.Errorf("loop continued after quit: %d messages", len(m.sent))
	}
}

func TestAllEditsApprovesLaterWrites(t *testing.T) {
	tl := newTestTools(t)
	m := &scripted{replies: []string{
		act(`{"tool":"write_file","path":"a.txt","content":"a"}`),
		act(`{"tool":"write_file","path":"b.txt","content":"b"}`),
		act(`{"tool":"run","command":"echo hi"}`),
		act(`{"tool":"done","summary":"s"}`),
	}}
	cfg, _ := baseConfig(tl, m, approver("a\nn\n", true))
	res, err := Run(t.Context(), cfg)
	if err != nil || len(res.Files) != 2 {
		t.Fatalf("%+v %v", res, err)
	}
	if len(res.Commands) != 0 {
		t.Error("'all edits' must not approve commands")
	}
}

func TestEOFOnPromptIsQuit(t *testing.T) {
	tl := newTestTools(t)
	m := &scripted{replies: []string{act(`{"tool":"write_file","path":"a.txt","content":"a"}`)}}
	cfg, _ := baseConfig(tl, m, approver("", true))
	if _, err := Run(t.Context(), cfg); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
}

func TestPromptAbortsOnCancel(t *testing.T) {
	r, w := io.Pipe()
	defer func() { _ = w.Close() }()
	done := make(chan struct{})
	close(done)
	ap := &Approver{In: bufio.NewReader(r), Out: io.Discard, Interactive: true, Done: done}
	if dec, _ := ap.Edit("a.txt"); dec != Quit {
		t.Fatalf("a cancelled prompt must quit, got %v", dec)
	}
}

func TestFormatErrorsAreCorrectedThenAbort(t *testing.T) {
	tl := newTestTools(t)
	m := &scripted{replies: []string{"no block", "```muse-action\n{bad\n```", "still nothing", "never reached"}}
	cfg, _ := baseConfig(tl, m, approver("", false))
	_, err := Run(t.Context(), cfg)
	if err == nil || !strings.Contains(err.Error(), "invalid actions") {
		t.Fatalf("got %v", err)
	}
	if len(m.sent) != 3 || !strings.Contains(m.sent[1], "not accepted") {
		t.Errorf("sent %d, second: %q", len(m.sent), m.sent[1])
	}
}

func TestFormatErrorCounterResets(t *testing.T) {
	tl := newTestTools(t)
	put(t, tl, "a.txt", "x")
	m := &scripted{replies: []string{"bad", "bad", act(`{"tool":"read_file","path":"a.txt"}`), "bad", "bad", act(`{"tool":"done","summary":"ok"}`)}}
	cfg, _ := baseConfig(tl, m, approver("", false))
	if _, err := Run(t.Context(), cfg); err != nil {
		t.Fatalf("two errors, a good action and two more must not abort: %v", err)
	}
}

func TestMultipleActionsRejected(t *testing.T) {
	tl := newTestTools(t)
	put(t, tl, "a.txt", "x")
	two := block(`{"tool":"read_file","path":"a.txt"}`) + "\n" + block(`{"tool":"run","command":"echo x > ran.txt"}`)
	m := &scripted{replies: []string{two, act(`{"tool":"done","summary":"ok"}`)}}
	cfg, _ := baseConfig(tl, m, approver("y\n", true))
	if _, err := Run(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(tl.SB.Root, "ran.txt")); err == nil {
		t.Fatal("neither action may run when two are sent")
	}
	if !strings.Contains(m.sent[1], "exactly one") {
		t.Errorf("correction: %q", m.sent[1])
	}
}

func TestStepAndOutboundLimits(t *testing.T) {
	tl := newTestTools(t)
	put(t, tl, "a.txt", "x")
	loopRead := act(`{"tool":"read_file","path":"a.txt"}`)
	m := &scripted{replies: []string{loopRead, loopRead, loopRead, loopRead, loopRead}}
	cfg, _ := baseConfig(tl, m, approver("", false))
	cfg.MaxSteps = 3
	if _, err := Run(t.Context(), cfg); err == nil || !strings.Contains(err.Error(), "step limit") || len(m.sent) != 3 {
		t.Fatalf("err=%v sent=%d", err, len(m.sent))
	}
	m = &scripted{replies: []string{loopRead, loopRead, loopRead}}
	cfg, _ = baseConfig(tl, m, approver("", false))
	put(t, tl, "a.txt", strings.Repeat("line\n", 4000))
	cfg.MaxOutbound = 15000
	if _, err := Run(t.Context(), cfg); err == nil || !strings.Contains(err.Error(), "outbound") {
		t.Fatalf("err=%v", err)
	}
}

func TestToolErrorsGoBackToModel(t *testing.T) {
	tl := newTestTools(t)
	m := &scripted{replies: []string{
		act(`{"tool":"read_file","path":"../../etc/passwd"}`),
		act(`{"tool":"write_file","path":".git/hooks/post-commit","content":"x"}`),
		act(`{"tool":"replace","path":"missing.go","old":"a","new":"b"}`),
		act(`{"tool":"done","summary":"s"}`),
	}}
	cfg, _ := baseConfig(tl, m, approver("y\ny\n", true))
	if _, err := Run(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 3; i++ {
		if !strings.HasPrefix(m.sent[i], "<<RESULT nonce=") || !strings.Contains(m.sent[i], ">>\nError:") {
			t.Errorf("message %d should carry the error: %q", i, m.sent[i])
		}
	}
	if strings.Contains(m.sent[1], tl.SB.Root) {
		t.Error("errors must not leak absolute paths")
	}
}

func TestSecretFilesAndRedactionOnTheWire(t *testing.T) {
	tl := newTestTools(t)
	put(t, tl, ".env", "SESSION=topsecretvalue1234567890\n")
	put(t, tl, "cfg.go", "var token = \"ghp_"+"abcdefghijklmnopqrstuvwxyz0123456789\"\nvar ok = 1\n")
	put(t, tl, "other.pem", "PEMDATA")
	m := &scripted{replies: []string{
		act(`{"tool":"read_file","path":".env"}`),
		act(`{"tool":"read_file","path":"cfg.go"}`),
		act(`{"tool":"search","pattern":"ghp_","path":"."}`),
		act(`{"tool":"read_file","path":"other.pem"}`),
		act(`{"tool":"done","summary":"s"}`),
	}}
	cfg, _ := baseConfig(tl, m, approver("n\ny\n", true))
	if _, err := Run(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	all := strings.Join(m.sent, "\n----\n")
	if strings.Contains(all, "topsecretvalue") || strings.Contains(all, "ghp_abc") {
		t.Fatalf("secret reached the wire:\n%s", all)
	}
	if !strings.Contains(m.sent[1], "did not allow") || !strings.Contains(m.sent[2], "var ok = 1") {
		t.Errorf("unexpected replies: %q / %q", m.sent[1], m.sent[2])
	}
	if !strings.Contains(m.sent[4], "PEMDATA") {
		t.Errorf("an explicitly approved file should be sent: %q", m.sent[4])
	}
}

func TestSecretReadDeniedNonInteractive(t *testing.T) {
	tl := newTestTools(t)
	put(t, tl, ".env", "A=b\n")
	m := &scripted{replies: []string{act(`{"tool":"read_file","path":".env"}`), act(`{"tool":"done","summary":"s"}`)}}
	cfg, _ := baseConfig(tl, m, approver("y\n", false))
	if _, err := Run(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(m.sent[1], "A=b") {
		t.Fatal("non-interactive runs can never approve a secret read")
	}
}

func TestContextCancelStopsRun(t *testing.T) {
	tl := newTestTools(t)
	put(t, tl, "a.txt", "x")
	ctx, cancel := context.WithCancel(t.Context())
	m := &scripted{replies: []string{act(`{"tool":"read_file","path":"a.txt"}`), act(`{"tool":"read_file","path":"a.txt"}`)}}
	m.onSend = func(i int) {
		if i == 1 {
			cancel()
		}
	}
	cfg, _ := baseConfig(tl, m, approver("", false))
	if _, err := Run(ctx, cfg); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
	if len(m.sent) != 1 {
		t.Errorf("sent %d", len(m.sent))
	}
}

func TestMessengerErrorPropagates(t *testing.T) {
	tl := newTestTools(t)
	m := &scripted{}
	cfg, _ := baseConfig(tl, m, approver("", false))
	if _, err := Run(t.Context(), cfg); err == nil || !strings.Contains(err.Error(), "script exhausted") {
		t.Fatalf("got %v", err)
	}
}
