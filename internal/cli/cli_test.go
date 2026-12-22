package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Furtsy/musechat/internal/state"
)

func TestParseArgs(t *testing.T) {
	flags, err := parseArgs([]string{"chat", "hello", "--new", "--timeout=5", "--json"})
	if err != nil {
		t.Fatal(err)
	}
	if len(flags.args) != 2 || flags.args[0] != "chat" || flags.args[1] != "hello" {
		t.Fatalf("args = %#v", flags.args)
	}
	if !flags.has("new") || !flags.has("json") || flags.value("timeout") != "5" {
		t.Fatalf("flags = %#v", flags)
	}
}

func TestParseArgsMissingValue(t *testing.T) {
	if _, err := parseArgs([]string{"chat", "--timeout"}); err == nil {
		t.Fatal("missing value was accepted")
	}
}

func TestParseArgsRejectsUnknownFlags(t *testing.T) {
	for _, args := range [][]string{
		{"chat", "--timout", "5", "hello"},
		{"chat", "--state_dir", "/tmp/x"},
		{"chat", "--json=true"},
		{"chat", "-x"},
	} {
		if _, err := parseArgs(args); err == nil {
			t.Fatalf("accepted invalid args %#v", args)
		}
	}
}

func TestRuntimeRejectsBadTimeout(t *testing.T) {
	st := state.Empty()
	if _, _, err := makeRuntime(&st, flags{values: map[string]string{"timeout": "0"}, bools: map[string]bool{}}); err == nil {
		t.Fatal("zero timeout was accepted")
	}
	if _, _, err := makeRuntime(&st, flags{values: map[string]string{"timeout": "0.5"}, bools: map[string]bool{}}); err == nil {
		t.Fatal("sub-second timeout was accepted")
	}
	if _, _, err := makeRuntime(&st, flags{values: map[string]string{"timeout": "3601"}, bools: map[string]bool{}}); err == nil {
		t.Fatal("too-large timeout was accepted")
	}
	if _, _, err := makeRuntime(&st, flags{values: map[string]string{"timeout": "5"}, bools: map[string]bool{}}); err != nil {
		t.Fatalf("valid timeout rejected: %v", err)
	}
}

func TestRuntimeKeepsReplyTimeout(t *testing.T) {
	st := state.Empty()
	_, timeout, err := makeRuntime(&st, flags{values: map[string]string{"timeout": "90"}, bools: map[string]bool{}})
	if err != nil {
		t.Fatal(err)
	}
	if timeout != 90*time.Second {
		t.Fatalf("reply timeout = %s, want 90s", timeout)
	}
}

func TestHelpMentionsCoreCommands(t *testing.T) {
	text := helpText(makePainter(false))
	for _, command := range []string{
		"login", "chat", "history", "chats", "logout",
		"accounts", "account current", "account remove", "help",
		"-n, --new", "--limit",
	} {
		if !strings.Contains(text, command) {
			t.Fatalf("help is missing %q", command)
		}
	}
}

func TestConfigPathPrintsStateDir(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("MUSE_STATE_DIR", dir)
	var runErr error
	got := strings.TrimSpace(captureStdout(t, func() {
		runErr = configCommand([]string{"path"})
	}))
	if runErr != nil {
		t.Fatal(runErr)
	}
	if got != dir {
		t.Fatalf("config path = %q, want %q", got, dir)
	}
}

func TestDemoDumbTerminalPrintsOneFrame(t *testing.T) {
	t.Setenv("TERM", "dumb")
	file, err := os.CreateTemp(t.TempDir(), "demo-out")
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = file
	runErr := demoCommand(flags{values: map[string]string{}, bools: map[string]bool{}})
	os.Stdout = old
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if runErr != nil {
		t.Fatal(runErr)
	}
	data, err := os.ReadFile(file.Name())
	if err != nil {
		t.Fatal(err)
	}
	out := string(data)
	if !strings.Contains(out, "Muse") {
		t.Fatalf("demo output does not look like the sample frame:\n%s", out)
	}
	if strings.Contains(out, "\x1b[?1049h") {
		t.Fatal("demo used the alternate screen on a dumb terminal")
	}
	if strings.Contains(out, "\x1b[") {
		t.Fatal("demo emitted ANSI escapes on a dumb terminal")
	}
}

func TestBrokenConfigStillAllowsDoctorAndHelp(t *testing.T) {
	path := filepath.Join(t.TempDir(), "broken.toml")
	if err := os.WriteFile(path, []byte("proxy = \"socks5://x\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MUSE_CONFIG", path)
	code, stdout, _ := runIn(t, "doctor", "--json")
	if code != exitRuntime {
		t.Fatalf("doctor code = %d", code)
	}
	var report doctorReport
	if err := json.Unmarshal([]byte(stdout), &report); err != nil {
		t.Fatalf("doctor output: %v", err)
	}
	if c := findCheck(t, report.Checks, "config"); c.Status != statusFail {
		t.Fatalf("config check = %+v", c)
	}
	if code, _, _ := runIn(t, "--help"); code != exitOK {
		t.Fatalf("help with a broken config = %d", code)
	}
}

func TestParseShortFlagsAndArguments(t *testing.T) {
	f := flags{values: map[string]string{}, bools: map[string]bool{}}

	for _, arg := range []string{"-h", "-v", "-r", "-n", "-", "file.txt"} {
		if err := f.parseShort(arg); err != nil {
			t.Fatalf("parseShort(%q) err = %v", arg, err)
		}
	}

	for _, name := range []string{"help", "version", "raw", "new"} {
		if !f.has(name) {
			t.Errorf("%s not set", name)
		}
	}
	if len(f.args) != 2 || f.args[0] != "-" || f.args[1] != "file.txt" {
		t.Fatalf("args = %#v", f.args)
	}

	err := f.parseShort("-x")
	if code, _ := classify(err); code != exitUsage || !strings.Contains(err.Error(), `unknown flag "-x"`) {
		t.Fatalf("unknown short err = %v (code %d)", err, code)
	}
}

func TestFlagRangeHelpers(t *testing.T) {
	f := flags{values: map[string]string{}}

	if got, err := f.intInRange("limit", 1, 10, 4); err != nil || got != 4 {
		t.Fatalf("default = %d, %v", got, err)
	}
	f.values["limit"] = "7"
	if got, err := f.intInRange("limit", 1, 10, 4); err != nil || got != 7 {
		t.Fatalf("explicit = %d, %v", got, err)
	}
	for _, bad := range []string{"abc", "0", "11"} {
		f.values["limit"] = bad
		_, err := f.intInRange("limit", 1, 10, 4)
		if code, _ := classify(err); code != exitUsage {
			t.Errorf("limit=%q err = %v (code %d)", bad, err, code)
		}
	}

	if got, err := f.secondsInRange("timeout", 600, 30*time.Second); err != nil || got != 30*time.Second {
		t.Fatalf("default seconds = %v, %v", got, err)
	}
	f.values["timeout"] = "2.5"
	if got, err := f.secondsInRange("timeout", 600, 30*time.Second); err != nil || got != 2500*time.Millisecond {
		t.Fatalf("explicit seconds = %v, %v", got, err)
	}
	for _, bad := range []string{"abc", "0", "601"} {
		f.values["timeout"] = bad
		_, err := f.secondsInRange("timeout", 600, 30*time.Second)
		if code, _ := classify(err); code != exitUsage {
			t.Errorf("timeout=%q err = %v (code %d)", bad, err, code)
		}
	}
}
