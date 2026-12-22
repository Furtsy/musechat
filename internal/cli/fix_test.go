package cli

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Furtsy/musechat/internal/chat"
	"github.com/Furtsy/musechat/internal/chat/chattest"
	"github.com/Furtsy/musechat/internal/hatch"
	"github.com/Furtsy/musechat/internal/httpx"
	"github.com/Furtsy/musechat/internal/state"
)

func TestFixPromptContainsContextAndRedacts(t *testing.T) {
	prompt := fixPrompt(fixInput{
		cmd: "deploy --token ghp_" + "abcdefghijklmnopqrstuvwxyz0123456789", exit: "127",
		output: "error: PASSWORD=hunter2 rejected", osName: "linux", shell: "zsh", cwdBase: "myproj",
	})
	for _, want := range []string{"OS: linux", "Shell: zsh", "Working directory: myproj", "Exit code: 127", "corrected command"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt lacks %q:\n%s", want, prompt)
		}
	}
	for _, secret := range []string{"ghp_abc", "hunter2"} {
		if strings.Contains(prompt, secret) {
			t.Errorf("prompt leaks %q:\n%s", secret, prompt)
		}
	}
}

func TestTailFileKeepsLastLines(t *testing.T) {
	var b strings.Builder
	for i := 1; i <= 100; i++ {
		fmt.Fprintf(&b, "line %d\n", i)
	}
	path := filepath.Join(t.TempDir(), "out.log")
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := tailFile(path, fixOutputLines)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(got, "\n")
	if len(lines) != fixOutputLines || lines[0] != "line 61" || lines[len(lines)-1] != "line 100" {
		t.Fatalf("got %d lines, first %q last %q", len(lines), lines[0], lines[len(lines)-1])
	}
	if _, err := tailFile(filepath.Join(t.TempDir(), "missing"), 5); err == nil {
		t.Fatal("missing file accepted")
	}
}

func TestTailFileCapsHugeFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "big.log")
	if err := os.WriteFile(path, []byte(strings.Repeat("x", 2*fixTailBytes)+"\nend\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := tailFile(path, fixOutputLines)
	if err != nil || len(got) > fixOutputCap || !strings.HasSuffix(got, "end") {
		t.Fatalf("len=%d err=%v", len(got), err)
	}
}

func TestFixInputValidation(t *testing.T) {
	for _, argv := range [][]string{{"fix"}, {"fix", "--cmd", "ls", "--exit", "abc"}} {
		f, err := parseArgs(argv)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fixInputFrom(f); err == nil {
			t.Errorf("%v accepted", argv)
		} else if code, _ := classify(err); code != exitUsage {
			t.Errorf("%v: code %d", argv, code)
		}
	}
	f, _ := parseArgs([]string{"fix", "--cmd", " git psuh ", "--exit", "1"})
	input, err := fixInputFrom(f)
	if err != nil || input.cmd != "git psuh" || input.exit != "1" || input.cwdBase == "" {
		t.Fatalf("input = %+v err=%v", input, err)
	}
}

func TestPrintReplyIsBare(t *testing.T) {
	var out bytes.Buffer
	if err := printReply(&out, "  Use `git push`.\x1b[2J \n", false); err != nil {
		t.Fatal(err)
	}
	if out.String() != "Use `git push`.[2J\n" || strings.Contains(out.String(), "\x1b") {
		t.Fatalf("out = %q", out.String())
	}
	out.Reset()
	_ = printReply(&out, "hi", true)
	if !strings.Contains(out.String(), `"reply": "hi"`) {
		t.Fatalf("json = %q", out.String())
	}
}

func TestFixCommandFromEnvNotArgv(t *testing.T) {
	const tricky = `echo "a b" --flag 'x' $(reboot)`
	t.Setenv("MY_CMD", tricky)
	t.Setenv(fixEnvVar, "from default env")
	f, _ := parseArgs([]string{"fix", "--cmd-env", "MY_CMD", "--exit", "2"})
	input, err := fixInputFrom(f)
	if err != nil || input.cmd != tricky {
		t.Fatalf("input = %+v err=%v", input, err)
	}
	f, _ = parseArgs([]string{"fix"})
	if input, err = fixInputFrom(f); err != nil || input.cmd != "from default env" {
		t.Fatalf("default env: %+v err=%v", input, err)
	}
	f, _ = parseArgs([]string{"fix", "--cmd", "explicit"})
	if input, err = fixInputFrom(f); err != nil || input.cmd != "explicit" {
		t.Fatalf("--cmd: %+v err=%v", input, err)
	}
	t.Setenv("EMPTY_CMD", "  ")
	for _, argv := range [][]string{{"fix", "--cmd-env", "EMPTY_CMD"}, {"fix", "--cmd-env", "UNSET_VAR_FOR_TEST"}, {"fix", "--cmd", "a", "--cmd-env", "MY_CMD"}} {
		f, _ := parseArgs(argv)
		if _, err := fixInputFrom(f); err == nil {
			t.Errorf("%v accepted", argv)
		} else if code, _ := classify(err); code != exitUsage {
			t.Errorf("%v: code %d", argv, code)
		}
	}
}

func TestTailFileRedactsBeforeCutting(t *testing.T) {
	var b strings.Builder
	b.WriteString("-----BEGIN RSA " + "PRIVATE KEY-----\n")
	for i := 0; i < 60; i++ {
		fmt.Fprintf(&b, "KEYLINE%02dabcdefghijklmnopqrstuvwxyz\n", i)
	}
	b.WriteString("-----END RSA PRIVATE KEY-----\nlast line\npassword: one two three\n")
	path := filepath.Join(t.TempDir(), "out.log")
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := tailFile(path, 5)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, "KEYLINE") || strings.Contains(got, "PRIVATE KEY") || strings.Contains(got, "two three") || !strings.Contains(got, "last line") {
		t.Fatalf("tail = %q", got)
	}
}

func TestSideAskLeavesNoSavedChat(t *testing.T) {
	mock := chattest.Start(t, chattest.Options{})
	st := &state.State{Cookies: map[string]string{}, CurrentSession: "mine", Sessions: []state.Session{{SessionID: "mine", Title: "Mine"}}}
	client := hatch.NewWithURL(st, httpx.New(nil, ""), mock.URL(), 5*time.Second, nil)
	if err := client.Connect(); err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	service := chat.New(client, st, 5*time.Second, nil)
	service.PollInterval = 20 * time.Millisecond
	reply, err := sideAsk(st, service)("hello mock")
	if err != nil || reply == "" {
		t.Fatalf("reply %q err %v", reply, err)
	}
	if st.CurrentSession != "mine" || len(st.Sessions) != 1 || st.Sessions[0].SessionID != "mine" || st.Sessions[0].UpdatedAt != "" {
		t.Fatalf("side chat left in state: current=%q sessions=%+v", st.CurrentSession, st.Sessions)
	}
}

func TestShellNameFollowsEnvironment(t *testing.T) {
	t.Setenv("SHELL", "/bin/bash")
	if got := shellName(); got != "bash" {
		t.Fatalf("shellName with SHELL=/bin/bash = %q, want bash", got)
	}

	t.Setenv("SHELL", "")
	if runtime.GOOS == "windows" {
		t.Setenv("PSModulePath", `C:\Windows\System32\WindowsPowerShell\v1.0\Modules`)
		if got := shellName(); got != "powershell" {
			t.Fatalf("shellName with PSModulePath = %q, want powershell", got)
		}
		t.Setenv("PSModulePath", "")
		if got := shellName(); got != "cmd" {
			t.Fatalf("shellName without PSModulePath = %q, want cmd", got)
		}
		return
	}
	if got := shellName(); got != "sh" {
		t.Fatalf("shellName on non-Windows = %q, want sh", got)
	}
}

func TestFixInputFromNormalizesExitAndReadsOutputFile(t *testing.T) {
	outputPath := filepath.Join(t.TempDir(), "failure.log")
	if err := os.WriteFile(outputPath, []byte("first line\nsecond line\nboom\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f := flags{values: map[string]string{
		"cmd":         "  go test ./...  ",
		"exit":        "007",
		"output-file": outputPath,
	}, bools: map[string]bool{}}

	input, err := fixInputFrom(f)
	if err != nil {
		t.Fatal(err)
	}

	if input.cmd != "go test ./..." {
		t.Fatalf("cmd = %q, want trimmed command", input.cmd)
	}
	if input.exit != "7" {
		t.Fatalf("exit = %q, want 7", input.exit)
	}
	if input.osName != runtime.GOOS || input.shell == "" {
		t.Fatalf("platform fields = %q/%q", input.osName, input.shell)
	}
	if input.cwdBase == "" {
		t.Fatal("cwdBase is empty")
	}
	if !strings.Contains(input.output, "boom") {
		t.Fatalf("output = %q, want tail containing boom", input.output)
	}
}

func TestFixCommandReportsMissingOutputFileBeforeDialing(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing.log")
	f := flags{values: map[string]string{
		"cmd":         "echo hi",
		"output-file": missing,
	}, bools: map[string]bool{}}

	err := fixCommand(&state.State{Cookies: map[string]string{}}, f, func(string, string) {})
	if err == nil || !strings.Contains(err.Error(), "cannot read --output-file") {
		t.Fatalf("fixCommand error = %v, want output-file failure", err)
	}
}
