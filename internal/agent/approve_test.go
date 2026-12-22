package agent

import (
	"bufio"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func noPaint(_, text string) string { return text }

func TestConsent(t *testing.T) {
	dir := t.TempDir() + "/state"
	if HasConsent(dir) || HasConsent("") {
		t.Fatal("no consent yet")
	}
	if err := RecordConsent(dir); err != nil {
		t.Fatal(err)
	}
	if !HasConsent(dir) {
		t.Fatal("consent should be stored")
	}
	if !strings.Contains(ConsentNotice, "Meta") || !strings.Contains(ConsentNotice, "terms") {
		t.Error("notice must mention Meta's service and its terms")
	}
}

func TestSafeCommandsAutoApproveOnlyWithFlag(t *testing.T) {
	ap := approver("", false)
	if dec, _ := ap.Command("git status"); dec != No {
		t.Error("allowlist needs --allow-safe-commands")
	}
	ap.AllowSafe = true
	if dec, _ := ap.Command("git status"); dec != Yes {
		t.Error("safe command should pass with the flag")
	}
	if dec, _ := ap.Command("git status; rm -rf ."); dec != No {
		t.Error("metacharacters must never match the allowlist")
	}
	ap.Interactive = true
	ap.In = approverReader("y\n")
	if dec, _ := ap.Command("rm -rf ."); dec != Yes {
		t.Error("interactive yes approves")
	}
	ap.In = approverReader("\n")
	if dec, _ := ap.Command("rm -rf ."); dec != No {
		t.Error("default answer is no")
	}
}

func TestSecretQuitPropagates(t *testing.T) {
	a := &Approver{In: approverReader(""), Out: io.Discard, Interactive: true}
	if got := a.Secret("a/.env"); got != Quit {
		t.Fatalf("EOF on a secret prompt must quit, got %v", got)
	}
	a = &Approver{In: approverReader("q\n"), Out: io.Discard, Interactive: true}
	if got := a.Secret("a/.env"); got != Quit {
		t.Fatalf("q must quit, got %v", got)
	}
	tl := newTestTools(t)
	put(t, tl, ".env", "A=1\n")
	m := &scripted{replies: []string{act(`{"tool":"read_file","path":".env"}`)}}
	cfg, _ := baseConfig(tl, m, approver("q\n", true))
	if _, err := Run(t.Context(), cfg); !errors.Is(err, errQuit) {
		t.Fatalf("quit at the secret prompt must stop the run: %v", err)
	}
}

func TestAskWhitespaceEOFIsQuit(t *testing.T) {
	a := &Approver{In: approverReader("  \t"), Out: io.Discard, Interactive: true}
	if dec, _ := a.Command("ls"); dec != Quit {
		t.Fatalf("whitespace then EOF must quit, got %v", dec)
	}
}

func TestAskDoesNotLeakGoroutines(t *testing.T) {
	r, w := io.Pipe()
	defer func() { _ = w.Close() }()
	a := &Approver{In: bufio.NewReader(r), Out: io.Discard, Interactive: true}
	defer a.close()
	before := runtime.NumGoroutine()
	for range 30 {
		done := make(chan struct{})
		a.Done = done
		go func() { time.Sleep(2 * time.Millisecond); close(done) }()
		if dec, _ := a.Edit("a.txt"); dec != Quit {
			t.Fatalf("cancelled prompt must quit, got %v", dec)
		}
	}
	if grew := runtime.NumGoroutine() - before; grew > 4 {
		t.Fatalf("goroutines grew by %d over 30 cancelled prompts", grew)
	}
	// The read left in flight is reused: the next line feeds the next prompt.
	a.Done = nil
	go func() { _, _ = w.Write([]byte("y\n")) }()
	if dec, _ := a.Edit("a.txt"); dec != Yes {
		t.Fatalf("pending read lost, got %v", dec)
	}
}

func TestAskDoneCheckedBeforeReading(t *testing.T) {
	done := make(chan struct{})
	close(done)
	var out strings.Builder
	a := &Approver{In: approverReader("y\n"), Out: &out, Interactive: true, Done: done}
	if dec, _ := a.Edit("a"); dec != Quit || out.Len() != 0 {
		t.Fatalf("dec=%v out=%q", dec, out.String())
	}
}

func TestApproverAcceptsOnlyWholeWords(t *testing.T) {
	for in, want := range map[string]Decision{
		"y\n": Yes, "YES\n": Yes, " yes \n": Yes, "n\n": No, "No\n": No, "\n": No,
		"q\n": Quit, "quit\n": Quit, "a\n": Yes, "ALL\n": Yes,
		"abort\nabort\nabort\ny\n": No, "yep\nnope\nquux\ny\n": No, "maybe\ny\n": Yes,
	} {
		a := &Approver{In: approverReader(in), Out: io.Discard, Interactive: true}
		if got, _ := a.Edit("f"); got != want {
			t.Errorf("Edit(%q) = %v, want %v", in, got, want)
		}
	}
	for _, in := range []string{"abort\nabort\nabort\ny\n", "all\n", "always\n\n"} {
		a := &Approver{In: approverReader(in), Out: io.Discard, Interactive: true}
		if got, _ := a.Command("rm x"); got == Yes {
			t.Errorf("Command(%q) approved", in)
		}
	}
	a := &Approver{In: approverReader("abort\nabort\nabort\ny\n"), Out: io.Discard, Interactive: true}
	a.Edit("f")
	rest, _ := a.In.ReadString('\n')
	if rest != "y\n" {
		t.Errorf("after three bad answers the next line must stay unread, got %q", rest)
	}
}

func TestSecretEditsAlwaysAskEvenWithAutoEdits(t *testing.T) {
	a := &Approver{In: approverReader(""), Out: io.Discard, Interactive: false, AutoEdits: true}
	if dec, _ := a.EditSecret(".env"); dec != No {
		t.Fatalf("non-interactive secret edit must be denied, got %v", dec)
	}
	a = &Approver{In: approverReader("n\n"), Out: io.Discard, Interactive: true, AutoEdits: true}
	if dec, _ := a.EditSecret(".env"); dec != No {
		t.Fatalf("secret edit under --auto-edits must ask, got %v", dec)
	}
	a = &Approver{In: approverReader("a\n"), Out: io.Discard, Interactive: true, AutoEdits: true}
	if dec, _ := a.EditSecret(".env"); dec == Yes {
		t.Fatalf("\"all\" is not an answer for a secret edit, got %v", dec)
	}

	tl := newTestTools(t)
	path := put(t, tl, ".env", "A=oldvalue1\n")
	m := &scripted{replies: []string{
		act(`{"tool":"replace","path":".env","old":"A=oldvalue1","new":"A=2"}`),
		act(`{"tool":"done","summary":"s"}`),
	}}
	ap := approver("y\nn\n", true) // y: let Muse touch the file, n: this change
	ap.AutoEdits = true
	cfg, _ := baseConfig(tl, m, ap)
	if _, err := Run(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); string(got) != "A=oldvalue1\n" {
		t.Fatalf("auto-edits wrote a secrets file without a per-change yes: %q", got)
	}
}

func TestAllEditsOnlyAfterSuccessfulApplyAndPerRun(t *testing.T) {
	a := &Approver{In: approverReader("a\n"), Out: io.Discard, Interactive: true}
	if dec, _ := a.Edit("f"); dec != Yes || a.allEdits {
		t.Fatalf("all must not be active before the change applied: %v %v", dec, a.allEdits)
	}
	if dec, _ := a.Edit("g"); dec != No { // EOF -> quit actually; allEdits must be unset
		_ = dec
	}
	a = &Approver{In: approverReader("a\n"), Out: io.Discard, Interactive: true}
	a.Edit("f")
	a.Applied()
	if dec, _ := a.Edit("g"); dec != Yes {
		t.Fatal("all edits should apply after the first change applied")
	}
	a.reset()
	if a.allEdits {
		t.Fatal("reset must clear all edits")
	}

	// Through Run: a failing first apply must not switch auto approval on.
	tl := newTestTools(t)
	put(t, tl, "a.txt", "one\n")
	m := &scripted{replies: []string{
		act(`{"tool":"write_file","path":"a.txt","content":"two\n"}`),
		act(`{"tool":"write_file","path":"b.txt","content":"b\n"}`),
		act(`{"tool":"done","summary":"s"}`),
	}}
	tl.BackupDir = "" // backup fails, so the first change cannot apply
	ap := approver("a\nn\n", true)
	cfg, _ := baseConfig(tl, m, ap)
	if _, err := Run(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(tl.SB.Root, "b.txt")); err == nil {
		t.Fatal("a failed first apply turned on all-edits")
	}
	if ap.allEdits {
		t.Fatal("allEdits set although apply failed")
	}
}
