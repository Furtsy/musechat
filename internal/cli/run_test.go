package cli

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Furtsy/musechat/internal/state"
)

// captureStderr is captureStdout for os.Stderr.
func captureStderr(t *testing.T, run func()) string {
	t.Helper()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	original := os.Stderr
	os.Stderr = writer
	run()
	os.Stderr = original
	_ = writer.Close()
	data, _ := io.ReadAll(reader)
	return string(data)
}

// runIn runs the CLI against a fresh temp state directory and returns the exit
// code and what it printed. No test here reaches the network.
func runIn(t *testing.T, argv ...string) (int, string, string) {
	t.Helper()
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	return runWithState(t, argv...)
}

func runWithState(t *testing.T, argv ...string) (code int, stdout, stderr string) {
	t.Helper()
	stderr = captureStderr(t, func() {
		stdout = captureLarge(t, func() { code = Run(argv) })
	})
	return code, stdout, stderr
}

func TestRunPrintsVersionAndExitsZero(t *testing.T) {
	code, out, _ := runIn(t, "--version")
	if code != exitOK || strings.TrimSpace(out) == "" {
		t.Fatalf("code=%d out=%q", code, out)
	}
}

func TestRunHelpFlagAndCommandPrintUsage(t *testing.T) {
	for _, argv := range [][]string{{"--help"}, {"help"}} {
		code, out, _ := runIn(t, argv...)
		if code != exitOK || !strings.Contains(out, "login") {
			t.Fatalf("%v: code=%d out=%q", argv, code, out)
		}
	}
}

func TestRunUnknownCommandExitsTwoWithPlainError(t *testing.T) {
	code, _, errOut := runIn(t, "frobnicate")
	if code != exitUsage || !strings.Contains(errOut, `error: unknown command "frobnicate"`) {
		t.Fatalf("code=%d stderr=%q", code, errOut)
	}
}

func TestRunUnknownCommandJSONErrorSchema(t *testing.T) {
	code, out, _ := runIn(t, "frobnicate", "--json")
	if code != exitUsage {
		t.Fatalf("code = %d", code)
	}
	var got jsonError
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("stdout is not one JSON object: %q (%v)", out, err)
	}
	if got.Code != kindUsage || !strings.Contains(got.Error, "frobnicate") {
		t.Fatalf("got %#v", got)
	}
	if !strings.HasPrefix(out, `{"error":`) || strings.Count(strings.TrimSpace(out), "\n") != 0 {
		t.Fatalf("error must be one compact line, error before code: %q", out)
	}
}

func TestRunBadFlagExitsTwo(t *testing.T) {
	code, _, errOut := runIn(t, "chat", "--timout", "5")
	if code != exitUsage || !strings.HasPrefix(errOut, "error:") {
		t.Fatalf("code=%d stderr=%q", code, errOut)
	}
}

func TestRunStateDirFlagSelectsDirectory(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", "")
	dir := t.TempDir()
	code, out, _ := runWithState(t, "config", "path", "--state-dir", dir)
	if code != exitOK || strings.TrimSpace(out) != dir {
		t.Fatalf("code=%d out=%q want %q", code, out, dir)
	}
}

func TestRunConfigUnknownSubcommandExitsTwo(t *testing.T) {
	code, _, errOut := runIn(t, "config", "bogus")
	if code != exitUsage || !strings.Contains(errOut, `unknown config command "bogus"`) {
		t.Fatalf("code=%d stderr=%q", code, errOut)
	}
}

func TestRunStatusWhenLoggedOutExitsThreeWithJSON(t *testing.T) {
	code, out, _ := runIn(t, "status", "--json")
	if code != exitAuth {
		t.Fatalf("code = %d, want %d", code, exitAuth)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil || got["logged_in"] != false {
		t.Fatalf("out=%q err=%v", out, err)
	}
}

func TestRunWhoamiWhenLoggedOutPrintsHint(t *testing.T) {
	code, out, _ := runIn(t, "whoami")
	if code != exitAuth || !strings.Contains(out, "Not logged in") {
		t.Fatalf("code=%d out=%q", code, out)
	}
}

func TestStatusCommandReportsLocalSession(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	st := state.Empty()
	st.AccessToken = "token"
	st.ViewerID = "viewer-1"
	st.VMID = "vm-9"
	st.Cookies[sessionCookie] = "cookie"
	if err := state.Save(&st); err != nil {
		t.Fatal(err)
	}
	code, out, _ := runWithState(t, "status")
	if code != exitOK || !strings.Contains(out, "viewer-1") || !strings.Contains(out, "vm-9") {
		t.Fatalf("code=%d out=%q", code, out)
	}
	code, out, _ = runWithState(t, "status", "--json")
	if code != exitOK || strings.Contains(out, "cookie") || strings.Contains(out, "token") {
		t.Fatalf("json status leaked a secret or failed: code=%d out=%q", code, out)
	}
}

func TestRunNewStartsChatAndPersistsIt(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	code, out, _ := runWithState(t, "new", "--json")
	if code != exitOK {
		t.Fatalf("code = %d", code)
	}
	var got map[string]string
	if err := json.Unmarshal([]byte(out), &got); err != nil || got["session_id"] == "" {
		t.Fatalf("out=%q err=%v", out, err)
	}
	st, err := state.Load()
	if err != nil || st.CurrentSession != got["session_id"] {
		t.Fatalf("saved session = %q, want %q (%v)", st.CurrentSession, got["session_id"], err)
	}
	code, out, _ = runWithState(t, "new", "--no-color")
	if code != exitOK || !strings.Contains(out, "Started a new chat") {
		t.Fatalf("code=%d out=%q", code, out)
	}
}

func TestRunCommandsExitTwoOnUsageErrorsBeforeConnecting(t *testing.T) {
	cases := [][]string{
		{"open"},
		{"history", "--limit", "0"},
		{"history", "--limit", "9999"},
		{"chat", "hi", "--timeout", "0"},
		{"export", "--format", "xml"},
		{"export", "--all", "--session", "x"},
		{"account", "switch"},
		{"account", "remove"},
		{"account", "bogus"},
		{"search"},
		{"search", "--limit", "0", "x"},
		{"completion", "tcsh"},
		{"init", "tcsh"},
		{"serve", "--addr", "0.0.0.0:11435"},
		{"fix"},
	}
	for _, argv := range cases {
		code, _, errOut := runIn(t, argv...)
		if code != exitUsage {
			t.Errorf("%v: code=%d stderr=%q, want %d", argv, code, errOut, exitUsage)
		}
	}
}

func TestRunUsageErrorJSONUsesKindUsage(t *testing.T) {
	code, out, _ := runIn(t, "open", "--json")
	var got jsonError
	if err := json.Unmarshal([]byte(out), &got); code != exitUsage || err != nil || got.Code != kindUsage {
		t.Fatalf("code=%d out=%q err=%v", code, out, err)
	}
}

func TestRunAccountListEmptyAndJSON(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	code, out, _ := runWithState(t, "accounts")
	if code != exitOK || !strings.Contains(out, "No saved accounts") {
		t.Fatalf("code=%d out=%q", code, out)
	}
	code, out, _ = runWithState(t, "account", "list", "--json")
	if code != exitOK {
		t.Fatalf("code=%d", code)
	}
	var list []any
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		t.Fatalf("out=%q err=%v", out, err)
	}
}

func TestRunAccountCurrentWhenLoggedOut(t *testing.T) {
	code, out, _ := runIn(t, "account", "current")
	if code != exitOK || !strings.Contains(out, "No active account") {
		t.Fatalf("code=%d out=%q", code, out)
	}
}

func TestRunAccountLifecycleListSwitchRemove(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	st := freshLogin(t, "viewer-a", "cookie-a")
	if err := state.Save(&st); err != nil {
		t.Fatal(err)
	}
	code, out, _ := runWithState(t, "account", "current")
	if code != exitOK || strings.TrimSpace(out) == "" {
		t.Fatalf("current: code=%d out=%q", code, out)
	}
	code, out, _ = runWithState(t, "account", "list")
	if code != exitOK || !strings.Contains(out, "1.") {
		t.Fatalf("list: code=%d out=%q", code, out)
	}
	code, out, _ = runWithState(t, "account", "switch", "1", "--json")
	if code != exitOK || !strings.Contains(out, "{") {
		t.Fatalf("switch: code=%d out=%q", code, out)
	}
	code, out, _ = runWithState(t, "account", "remove", "1")
	if code != exitOK || !strings.Contains(out, "Removed") {
		t.Fatalf("remove: code=%d out=%q", code, out)
	}
	code, _, errOut := runWithState(t, "account", "remove", "1")
	if code != exitRuntime || errOut == "" {
		t.Fatalf("removing a missing account: code=%d stderr=%q", code, errOut)
	}
}

func TestRunLogoutEndsLocalSession(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	st := freshLogin(t, "viewer-a", "cookie-a")
	if err := state.Save(&st); err != nil {
		t.Fatal(err)
	}
	code, out, _ := runWithState(t, "logout")
	if code != exitOK || !strings.Contains(out, "Local session ended") {
		t.Fatalf("code=%d out=%q", code, out)
	}
	loaded, err := state.Load()
	if err != nil || loaded.LoggedIn() {
		t.Fatalf("still logged in after logout (%v)", err)
	}
	code, out, _ = runWithState(t, "logout", "--json")
	if code != exitOK || !strings.Contains(out, `"logged_in": false`) {
		t.Fatalf("code=%d out=%q", code, out)
	}
}

func TestRunDoctorJSONListsChecks(t *testing.T) {
	code, out, _ := runIn(t, "doctor", "--json")
	var report doctorReport
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("out=%q err=%v", out, err)
	}
	if len(report.Checks) == 0 || (code != exitOK && code != exitRuntime) {
		t.Fatalf("code=%d checks=%d", code, len(report.Checks))
	}
}

func TestRunDoctorTextPrintsHeaderAndExitsOneOnFailure(t *testing.T) {
	code, out, _ := runIn(t, "doctor", "--no-color")
	if !strings.HasPrefix(out, "musechat ") {
		t.Fatalf("out=%q", out)
	}
	failed := strings.Contains(out, "FAIL")
	if failed != (code == exitRuntime) {
		t.Fatalf("code=%d but failed=%v\n%s", code, failed, out)
	}
}

func TestPrintReportShowsFixLine(t *testing.T) {
	out := captureStdout(t, func() {
		printReport(doctorReport{Version: "v", OS: "o", Arch: "a", Go: "g", Checks: []check{
			{Name: "state", Status: statusFail, Detail: "broken", Fix: "repair it"},
		}})
	})
	if !strings.Contains(out, "fix: repair it") || !strings.Contains(out, "broken") {
		t.Fatalf("out=%q", out)
	}
}

func TestRunCompletionAndInitPrintScripts(t *testing.T) {
	for _, argv := range [][]string{
		{"completion", "bash"}, {"completion", "zsh"}, {"completion", "fish"},
		{"init", "bash"}, {"init", "zsh"}, {"init", "fish"},
	} {
		code, out, _ := runIn(t, argv...)
		if code != exitOK || len(strings.TrimSpace(out)) == 0 {
			t.Errorf("%v: code=%d out=%q", argv, code, out)
		}
	}
}

func TestRunSearchFindsExportedChats(t *testing.T) {
	dir := t.TempDir()
	writeDoc(t, dir, "one.md", "2026-01-01T00:00:00Z", "# Trip\n\nlet us plan the lisbon trip\n")
	code, out, _ := runIn(t, "search", "lisbon", "--dir", dir, "--no-color")
	if code != exitOK || !strings.Contains(out, "one.md") || !strings.Contains(out, "lisbon") {
		t.Fatalf("code=%d out=%q", code, out)
	}
	code, out, _ = runIn(t, "search", "lisbon", "--dir", dir, "--json")
	var hits []searchHit
	if err := json.Unmarshal([]byte(out), &hits); code != exitOK || err != nil || len(hits) != 1 {
		t.Fatalf("code=%d out=%q err=%v", code, out, err)
	}
}

func TestRunSearchWithoutMatchesPrintsMessageAndEmptyJSONArray(t *testing.T) {
	dir := t.TempDir()
	code, out, _ := runIn(t, "search", "nothing", "--dir", dir)
	if code != exitOK || !strings.Contains(out, "No matches for nothing") {
		t.Fatalf("code=%d out=%q", code, out)
	}
	code, out, _ = runIn(t, "search", "nothing", "--dir", dir, "--json")
	if code != exitOK || strings.TrimSpace(out) != "[]" {
		t.Fatalf("code=%d out=%q", code, out)
	}
}

func TestRunSearchMissingDirExitsOneWithHint(t *testing.T) {
	code, _, errOut := runIn(t, "search", "x", "--dir", filepath.Join(t.TempDir(), "absent"))
	if code != exitRuntime || !strings.Contains(errOut, "musechat export --out") {
		t.Fatalf("code=%d stderr=%q", code, errOut)
	}
}

func TestRunDemoSnapshotPrintsFrame(t *testing.T) {
	code, out, _ := runIn(t, "demo", "--snapshot", "--no-color")
	if code != exitOK || !strings.Contains(out, "Muse") {
		t.Fatalf("code=%d out=%q", code, out)
	}
}

func TestRunWithCorruptStateExitsOne(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("MUSE_STATE_DIR", dir)
	if err := os.WriteFile(state.Path(), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, errOut := runWithState(t, "status")
	if code != exitRuntime || !strings.HasPrefix(errOut, "error:") {
		t.Fatalf("code=%d stderr=%q", code, errOut)
	}
	code, out, _ := runWithState(t, "status", "--json")
	var got jsonError
	if err := json.Unmarshal([]byte(out), &got); code != exitRuntime || err != nil || got.Code != kindRuntime {
		t.Fatalf("code=%d out=%q err=%v", code, out, err)
	}
}

func TestChatCommandRejectsOversizedStdinAsUsageError(t *testing.T) {
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		_, _ = writer.Write([]byte(strings.Repeat("a", maxStdinPromptBytes+10)))
		_ = writer.Close()
	}()
	original := os.Stdin
	os.Stdin = reader
	t.Cleanup(func() { os.Stdin = original; _ = reader.Close() })
	st := state.Empty()
	err = chatCommand(&st, flags{values: map[string]string{}, bools: map[string]bool{"stdin": true}}, nil, makePainter(false), func(string, string) {})
	if code, _ := classify(err); code != exitUsage {
		t.Fatalf("err=%v", err)
	}
}

func TestRunDemoWithoutTerminalExplainsSnapshot(t *testing.T) {
	t.Setenv("TERM", "xterm-256color")

	code, _, errOut := runIn(t, "demo")

	if code != exitUsage {
		t.Fatalf("code = %d, stderr = %q", code, errOut)
	}
	if !strings.Contains(errOut, "demo --snapshot") {
		t.Fatalf("stderr = %q", errOut)
	}
}
