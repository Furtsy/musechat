package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Furtsy/musechat/internal/agent"
	"github.com/Furtsy/musechat/internal/state"
)

type agentFakeSender struct {
	sessions []string
	newFlags []bool
	err      error
}

func (f *agentFakeSender) SendStream(_ context.Context, _, sessionID string, newSession bool, _ func(string)) (string, string, string, error) {
	f.sessions = append(f.sessions, sessionID)
	f.newFlags = append(f.newFlags, newSession)
	if f.err != nil {
		return "", "", "", f.err
	}
	return "reply", "m1", "side-chat-1", nil
}

func TestAgentMessengerUsesOneSideChat(t *testing.T) {
	st := &state.State{CurrentSession: "user-chat"}
	sender := &agentFakeSender{}
	m := &agentMessenger{sender: sender, st: st}
	for i := 0; i < 2; i++ {
		if text, err := m.Send(t.Context(), "hi"); err != nil || text != "reply" {
			t.Fatalf("Send: %q %v", text, err)
		}
	}
	if sender.sessions[0] != "" || !sender.newFlags[0] {
		t.Errorf("first message must open a new chat: %v %v", sender.sessions, sender.newFlags)
	}
	if sender.sessions[1] != "side-chat-1" || sender.newFlags[1] {
		t.Errorf("later messages must reuse it: %v %v", sender.sessions, sender.newFlags)
	}
	if st.CurrentSession != "user-chat" {
		t.Errorf("the user's current chat moved to %q", st.CurrentSession)
	}
	sender.err = errors.New("boom")
	if _, err := m.Send(t.Context(), "x"); err == nil {
		t.Error("errors must propagate")
	}
}

func TestParseAgentOptions(t *testing.T) {
	parse := func(args ...string) (agentOptions, error) {
		f, err := parseArgs(args)
		if err != nil {
			t.Fatal(err)
		}
		return parseAgentOptions(f)
	}
	opt, err := parse()
	if err != nil || opt.maxSteps != 25 || opt.commandTimeout != 120*time.Second {
		t.Fatalf("defaults: %+v %v", opt, err)
	}
	opt, err = parse("--max-steps", "7", "--command-timeout=2.5")
	if err != nil || opt.maxSteps != 7 || opt.commandTimeout != 2500*time.Millisecond {
		t.Fatalf("%+v %v", opt, err)
	}
	for _, args := range [][]string{{"--max-steps=0"}, {"--max-steps=999"}, {"--max-steps=x"}, {"--command-timeout=0"}, {"--command-timeout=99999"}} {
		if _, err := parse(args...); err == nil {
			t.Errorf("%v should be a usage error", args)
		}
	}
}

func TestAgentFlagsParse(t *testing.T) {
	f, err := parseArgs([]string{"agent", "--dry-run", "--auto-edits", "--allow-safe-commands", "--allow-broad-root", "--yes-i-understand", "fix", "it"})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"dry-run", "auto-edits", "allow-safe-commands", "allow-broad-root", "yes-i-understand"} {
		if !f.has(name) {
			t.Errorf("--%s not parsed", name)
		}
	}
	if len(f.args) != 3 || f.args[0] != "agent" {
		t.Errorf("args = %v", f.args)
	}
}

func TestAgentCommandsRegistered(t *testing.T) {
	table := commandTable()
	if _, ok := table["agent"]; !ok {
		t.Error("agent missing")
	}
	if _, ok := table["code"]; !ok {
		t.Error("code alias missing")
	}
	script, err := completionScript("bash")
	if err != nil || !strings.Contains(script, "agent") || !strings.Contains(script, "--dry-run") {
		t.Errorf("completion lacks agent: %v", err)
	}
	if !strings.Contains(helpText(makePainter(false)), "musechat agent") {
		t.Error("help lacks the agent")
	}
}

func TestEnsureAgentConsent(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir()+"/state")
	none := flags{values: map[string]string{}, bools: map[string]bool{}}
	yes := flags{values: map[string]string{}, bools: map[string]bool{"yes-i-understand": true}}

	err := ensureAgentConsent(none, false)
	var usage *usageError
	if !errors.As(err, &usage) {
		t.Fatalf("non-interactive without the flag must be a usage error, got %v", err)
	}
	if agent.HasConsent(state.Dir()) {
		t.Fatal("nothing may be stored when refusing")
	}
	if err := ensureAgentConsent(yes, false); err != nil {
		t.Fatal(err)
	}
	if !agent.HasConsent(state.Dir()) {
		t.Fatal("consent should be recorded")
	}
	if err := ensureAgentConsent(none, false); err == nil {
		t.Error("the flag is required on every non-interactive run, even after consent")
	}
}

func TestAgentTaskRequiresText(t *testing.T) {
	if task, err := agentTask([]string{"fix", "the", "bug"}, false); err != nil || task != "fix the bug" {
		t.Fatalf("%q %v", task, err)
	}
	devNull, err := os.Open(os.DevNull)
	if err != nil {
		t.Skip(err)
	}
	defer func() { _ = devNull.Close() }()
	old := os.Stdin
	os.Stdin = devNull
	defer func() { os.Stdin = old }()
	if _, err := agentTask(nil, false); err == nil {
		t.Error("empty task must be a usage error")
	}
}

func TestAgentCheck(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir()+"/s")
	if c := agentCheck(); c.Status != statusInfo || !strings.Contains(c.Detail, "not accepted") {
		t.Errorf("%+v", c)
	}
	if err := agent.RecordConsent(state.Dir()); err != nil {
		t.Fatal(err)
	}
	if c := agentCheck(); !strings.Contains(c.Detail, "accepted") || strings.Contains(c.Detail, "not accepted") {
		t.Errorf("%+v", c)
	}
}

func TestNewAgentToolsBuildsBackupDirAndScrubbedEnv(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	sb := &agent.Sandbox{Root: t.TempDir()}
	opt := agentOptions{commandTimeout: 3 * time.Second}

	tools := newAgentTools(sb, opt)

	if tools.SB != sb {
		t.Fatalf("tools.SB = %v, want %v", tools.SB, sb)
	}
	if tools.CommandTimeout != 3*time.Second {
		t.Fatalf("CommandTimeout = %s, want 3s", tools.CommandTimeout)
	}
	backupRoot := filepath.Join(state.Dir(), "agent-backups") + string(os.PathSeparator)
	if !strings.HasPrefix(tools.BackupDir, backupRoot) || filepath.Base(tools.BackupDir) == "" {
		t.Fatalf("BackupDir = %q, want under %q", tools.BackupDir, backupRoot)
	}
	if len(tools.Environ) == 0 {
		t.Fatal("Environ is empty, want scrubbed process environment")
	}
}

func TestOpenAgentAuditReportsUnusableStateDir(t *testing.T) {
	stateFile := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(stateFile, []byte("occupied"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MUSE_STATE_DIR", stateFile)

	_, err := openAgentAudit()
	if err == nil || !strings.Contains(err.Error(), "cannot create the state directory") {
		t.Fatalf("openAgentAudit error = %v, want state directory failure", err)
	}
}

func TestAgentCommandRejectsInvalidOptionsAndMissingTaskBeforeDialing(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	st := &state.State{Cookies: map[string]string{}}
	noLog := func(string, string) {}

	t.Run("bad max steps", func(t *testing.T) {
		err := agentCommand(
			st,
			flags{values: map[string]string{"max-steps": "0"}, bools: map[string]bool{}},
			[]string{"do", "work"},
			makePainter(false),
			noLog,
		)
		if err == nil || !strings.Contains(err.Error(), "--max-steps") {
			t.Fatalf("agentCommand error = %v, want --max-steps validation", err)
		}
	})

	t.Run("empty task", func(t *testing.T) {
		withStdin(t, "")
		err := agentCommand(
			st,
			flags{values: map[string]string{}, bools: map[string]bool{}},
			nil,
			makePainter(false),
			noLog,
		)
		if err == nil || !strings.Contains(err.Error(), "usage: musechat agent <task...>") {
			t.Fatalf("agentCommand error = %v, want missing task usage", err)
		}
	})

	t.Run("missing consent flag", func(t *testing.T) {
		withStdin(t, "")
		t.Chdir(t.TempDir())
		err := agentCommand(
			st,
			flags{values: map[string]string{}, bools: map[string]bool{}},
			[]string{"inspect", "the", "repo"},
			makePainter(false),
			noLog,
		)
		if err == nil || !strings.Contains(err.Error(), "--yes-i-understand") {
			t.Fatalf("agentCommand error = %v, want consent flag requirement", err)
		}
	})
}
