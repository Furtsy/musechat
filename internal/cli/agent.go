package cli

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Furtsy/musechat/internal/agent"
	"github.com/Furtsy/musechat/internal/chat"
	"github.com/Furtsy/musechat/internal/hatch"
	"github.com/Furtsy/musechat/internal/state"
)

const (
	maxAgentSteps          = 200
	backupDirTimestampForm = "20060102-150405"
)

// agentMessenger runs the whole task in one dedicated side chat. Like the
// other adapters it restores the user's current chat afterwards.
type agentMessenger struct {
	sender  streamSender
	st      *state.State
	session string
}

func (m *agentMessenger) Send(ctx context.Context, prompt string) (text string, err error) {
	withSideSession(m.st, func() {
		var used string
		text, _, used, err = m.sender.SendStream(ctx, prompt, m.session, m.session == "", nil)
		if err == nil {
			m.session = used
		}
	})
	return text, err
}

type agentOptions struct {
	maxSteps       int
	commandTimeout time.Duration
}

func parseAgentOptions(f flags) (agentOptions, error) {
	var opt agentOptions
	var err error
	defaultSteps := agent.DefaultMaxSteps
	if f.cfg.Agent.MaxSteps > 0 {
		defaultSteps = f.cfg.Agent.MaxSteps
	}
	defaultTimeout := agent.DefaultCommandTimeout
	if value := f.cfg.CommandTimeoutDuration(); value > 0 {
		defaultTimeout = value
	}
	if opt.maxSteps, err = f.intInRange("max-steps", 1, maxAgentSteps, defaultSteps); err != nil {
		return opt, err
	}
	opt.commandTimeout, err = f.secondsInRange("command-timeout", maxTimeoutSeconds, defaultTimeout)
	return opt, err
}

// agentTask returns the task from the arguments, the prompt or piped stdin.
func agentTask(rest []string, interactive bool) (string, error) {
	task := strings.TrimSpace(strings.Join(rest, " "))
	var err error
	switch {
	case task != "":
	case interactive:
		task, err = askLine("What should the agent do? ")
	default:
		task, err = readStdinPrompt(os.Stdin, nil)
	}
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(task) == "" {
		return "", usagef("usage: musechat agent <task...>")
	}
	return task, nil
}

// ensureAgentConsent shows the one-time notice. Without a terminal the caller
// must pass --yes-i-understand on every run.
func ensureAgentConsent(f flags, interactive bool) error {
	accepted := f.has("yes-i-understand")
	if !interactive && !accepted {
		return usagef("musechat agent needs --yes-i-understand when stdin is not a terminal")
	}
	dir := state.Dir()
	if agent.HasConsent(dir) {
		return nil
	}
	_, _ = fmt.Fprintln(os.Stderr, agent.ConsentNotice)
	if !accepted {
		answer, err := askLine("\nType yes to continue: ")
		if err != nil || !strings.EqualFold(answer, "yes") {
			return usagef("consent not given; nothing was sent")
		}
	}
	if err := agent.RecordConsent(dir); err != nil {
		return fmt.Errorf("cannot store consent: %w", err)
	}
	return nil
}

func agentSinks(f flags, p painter) func(agent.Event) {
	if !f.has("json") {
		return agent.HumanSink(os.Stdout, agent.Paint(p.paint))
	}
	stderrPaint := makePainter(isTTY(os.Stderr) && useColor(f))
	human, machine := agent.HumanSink(os.Stderr, agent.Paint(stderrPaint.paint)), agent.JSONSink(os.Stdout)
	return func(e agent.Event) {
		human(e)
		machine(e)
	}
}

func newAgentTools(sb *agent.Sandbox, opt agentOptions) *agent.Tools {
	stamp := time.Now().Format(backupDirTimestampForm)
	var suffix [4]byte
	_, _ = rand.Read(suffix[:])
	stamp += "-" + hex.EncodeToString(suffix[:])
	return &agent.Tools{
		SB:             sb,
		BackupDir:      filepath.Join(state.Dir(), "agent-backups", stamp),
		CommandTimeout: opt.commandTimeout,
		Environ:        agent.ScrubEnv(os.Environ()),
	}
}

// agentAudit appends one JSON line per executed command to the state
// directory. It records no output, prompt or environment.
type agentAudit struct {
	mu   sync.Mutex
	file *os.File
	enc  *json.Encoder
}

func openAgentAudit() (*agentAudit, error) {
	dir := state.Dir()
	if dir == "" {
		return nil, fmt.Errorf("cannot determine the state directory for the audit log")
	}
	if err := state.EnsureDir(dir); err != nil {
		return nil, fmt.Errorf("cannot create the state directory: %w", err)
	}
	path := filepath.Join(dir, "agent-audit.jsonl")
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("cannot open the agent audit log: %s is a symlink", path)
	} else if err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("cannot open the agent audit log: %w", err)
	}
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("cannot open the agent audit log: %w", err)
	}
	if runtime.GOOS != "windows" {
		if err := file.Chmod(0o600); err != nil {
			_ = file.Close()
			return nil, fmt.Errorf("cannot secure the agent audit log: %w", err)
		}
	}
	return &agentAudit{file: file, enc: json.NewEncoder(file)}, nil
}

func (a *agentAudit) Close() error { return a.file.Close() }

func (a *agentAudit) write(e agent.Event) {
	if e.Type != agent.EvCommand {
		return
	}
	exit := 0
	if e.Exit != nil {
		exit = *e.Exit
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	_ = a.enc.Encode(map[string]any{
		"time":    time.Now().Format(time.RFC3339),
		"command": e.Command,
		"exit":    exit,
		"ms":      e.Millis,
	})
}

func agentCommand(st *state.State, f flags, rest []string, p painter, log func(string, string)) error {
	opt, err := parseAgentOptions(f)
	if err != nil {
		return err
	}
	interactive := isTTY(os.Stdin)
	task, err := agentTask(rest, interactive)
	if err != nil {
		return err
	}
	root, err := os.Getwd()
	if err != nil {
		return err
	}
	sb, err := agent.NewSandbox(root, agent.SandboxOptions{AllowBroadRoot: f.has("allow-broad-root"), Protected: []string{state.Dir()}})
	if err != nil {
		return usagef("%w", err)
	}
	if err := ensureAgentConsent(f, interactive); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	emit := agentSinks(f, p)
	if f.cfg.Agent.Audit {
		audit, err := openAgentAudit()
		if err != nil {
			return err
		}
		defer func() { _ = audit.Close() }()
		inner := emit
		emit = func(e agent.Event) {
			audit.write(e)
			inner(e)
		}
	}
	return withConnection(st, f, log, func(_ *hatch.Client, service *chat.Service) error {
		cfg := agent.Config{
			Task:      task,
			Tools:     newAgentTools(sb, opt),
			Messenger: &agentMessenger{sender: service, st: st},
			Approver: &agent.Approver{
				In: stdinReader, Out: os.Stderr, Done: ctx.Done(), Interactive: interactive,
				AutoEdits: f.has("auto-edits") || f.cfg.Agent.AutoEdits,
				AllowSafe: f.has("allow-safe-commands") || f.cfg.Agent.AllowSafeCommands,
				Allow:     f.cfg.Agent.AllowCommands,
				Deny:      f.cfg.Agent.DenyCommands,
			},
			MaxSteps: opt.maxSteps,
			DryRun:   f.has("dry-run"),
			Emit:     emit,
		}
		res, err := agent.Run(ctx, cfg)
		emit(agent.Event{Type: agent.EvSummary, Step: res.Steps, Files: res.Files, Commands: res.Commands})
		return err
	})
}
