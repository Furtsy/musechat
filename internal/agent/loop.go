package agent

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Defaults and caps for one run.
const (
	DefaultMaxSteps       = 25
	DefaultMaxOutbound    = 400_000
	DefaultCommandTimeout = 120 * time.Second
	maxFormatErrors       = 3
	maxResultChars        = 40 << 10
)

// Messenger sends one message to the model's chat and returns its reply.
type Messenger interface {
	Send(ctx context.Context, prompt string) (string, error)
}

// Config describes one agent run.
type Config struct {
	Task        string
	Tools       *Tools
	Approver    *Approver
	Messenger   Messenger
	MaxSteps    int
	MaxOutbound int
	DryRun      bool
	// Emit receives every event; nil discards them.
	Emit func(Event)
}

// Result summarizes a run.
type Result struct {
	Steps    int
	Summary  string
	Files    []string
	Commands []string
	// Backups lists "file: restore command" lines for every overwritten file.
	Backups []string
}

var errQuit = errors.New("stopped by user")

type loop struct {
	cfg        Config
	res        Result
	outbound   int
	formatErrs int
}

// Run drives the model until it sends done, a limit is hit, the user quits or
// ctx is cancelled. Only a clean "done" returns a nil error.
func Run(ctx context.Context, cfg Config) (Result, error) {
	if cfg.MaxSteps <= 0 {
		cfg.MaxSteps = DefaultMaxSteps
	}
	if cfg.MaxOutbound <= 0 {
		cfg.MaxOutbound = DefaultMaxOutbound
	}
	if cfg.Approver != nil {
		cfg.Approver.reset()
		cfg.Approver.vet = func(command string, safeList bool) bool {
			return cfg.Tools.autoApprovable(ctx, command, safeList)
		}
		defer cfg.Approver.close()
	}
	l := &loop{cfg: cfg}
	l.emit(Event{Type: EvStart, Text: l.cfg.Tools.SB.Root})
	msg := FirstMessage(ctx, cfg.Task, cfg.Tools)
	for l.res.Steps < cfg.MaxSteps {
		msg = Redact(msg)
		if l.outbound+len(msg) > cfg.MaxOutbound {
			return l.res, l.stop("outbound character limit (%d) reached", cfg.MaxOutbound)
		}
		l.outbound += len(msg)
		l.res.Steps++
		reply, err := cfg.Messenger.Send(ctx, msg)
		if err != nil {
			return l.res, err
		}
		next, done, err := l.handleReply(ctx, reply)
		switch {
		case errors.Is(err, errQuit):
			return l.res, fmt.Errorf("%w: %w", errQuit, context.Canceled)
		case err != nil:
			return l.res, err
		case done:
			l.emit(Event{Type: EvDone, Text: l.res.Summary})
			return l.res, nil
		}
		msg = next
	}
	return l.res, l.stop("step limit (%d) reached", cfg.MaxSteps)
}

func (l *loop) stop(format string, args ...any) error {
	err := fmt.Errorf("agent stopped: "+format, args...)
	l.emit(Event{Type: EvError, Text: err.Error()})
	return err
}

func (l *loop) emit(e Event) {
	if l.cfg.Emit == nil {
		return
	}
	e.Step = l.res.Steps
	l.cfg.Emit(e)
}

func (l *loop) handleReply(ctx context.Context, reply string) (next string, done bool, err error) {
	act, prose, perr := ParseAction(reply)
	if prose != "" {
		l.emit(Event{Type: EvMessage, Text: prose})
	}
	if perr != nil {
		l.formatErrs++
		l.emit(Event{Type: EvError, Text: "bad action: " + perr.Error()})
		if l.formatErrs >= maxFormatErrors {
			return "", false, l.stop("the model sent %d invalid actions in a row", maxFormatErrors)
		}
		return correction(perr), false, nil
	}
	l.formatErrs = 0
	if act.Tool == ToolDone {
		l.res.Summary = act.Summary
		return "", true, nil
	}
	out, err := l.execute(ctx, act)
	if err != nil {
		return "", false, err
	}
	return frameResult(act.Tool, capOutput(out, maxResultChars)), false, nil
}

// frameResult wraps a tool result in a marker pair carrying a fresh random
// nonce. The model never sees the nonce before the result exists, so file or
// command text cannot forge the end of its own frame.
func frameResult(tool, body string) string {
	var raw [8]byte
	_, _ = rand.Read(raw[:])
	nonce := hex.EncodeToString(raw[:])
	return "<<RESULT nonce=" + nonce + " tool=" + tool + ">>\n" + body + "\n<<END " + nonce + ">>"
}

// execute runs one non-done action. A tool failure is returned as text for the
// model; only quitting or cancellation are errors.
func (l *loop) execute(ctx context.Context, act Action) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	var out string
	var err error
	switch act.Tool {
	case ToolRead:
		out, err = l.doRead(act)
	case ToolList:
		out, err = l.doList(act)
	case ToolSearch:
		out, err = l.doSearch(ctx, act)
	case ToolWrite:
		out, err = l.doChange(act, func(allow bool) (Change, error) { return l.cfg.Tools.planWrite(act.Path, act.Content, allow) })
	case ToolReplace:
		out, err = l.doChange(act, func(allow bool) (Change, error) { return l.cfg.Tools.planReplace(act.Path, act.Old, act.New, allow) })
	case ToolRun:
		out, err = l.doRun(ctx, act)
	}
	if errors.Is(err, errQuit) || ctx.Err() != nil {
		return "", errors.Join(err, ctx.Err())
	}
	if err != nil {
		l.emit(Event{Type: EvError, Tool: act.Tool, Path: act.Path, Text: err.Error()})
		return "Error: " + err.Error(), nil
	}
	return out, nil
}

func (l *loop) doRead(act Action) (string, error) {
	t := l.cfg.Tools
	text, size, err := t.ReadFile(act.Path, false)
	var secret *SecretError
	if errors.As(err, &secret) {
		switch l.cfg.Approver.Secret(secret.Path) {
		case Quit:
			return "", errQuit
		case No:
			return "", fmt.Errorf("%s is a secrets file; the user did not allow sending it", secret.Path)
		}
		text, size, err = t.ReadFile(act.Path, true)
	}
	if err != nil {
		return "", err
	}
	l.emit(Event{Type: EvTool, Tool: act.Tool, Path: act.Path, Bytes: size})
	if text == "" {
		return "(empty file)", nil
	}
	return text, nil
}

func (l *loop) doList(act Action) (string, error) {
	path := act.Path
	if path == "" {
		path = "."
	}
	text, n, err := l.cfg.Tools.ListDir(path)
	if err != nil {
		return "", err
	}
	l.emit(Event{Type: EvTool, Tool: act.Tool, Path: path, Count: n})
	if text == "" {
		return "(empty directory)", nil
	}
	return text, nil
}

func (l *loop) doSearch(ctx context.Context, act Action) (string, error) {
	path := act.Path
	if path == "" {
		path = "."
	}
	text, n, err := l.cfg.Tools.Search(ctx, act.Pattern, path)
	if err != nil {
		return "", err
	}
	l.emit(Event{Type: EvTool, Tool: act.Tool, Path: path, Count: n})
	if n == 0 {
		return "no matches", nil
	}
	return text, nil
}

func (l *loop) doChange(act Action, plan func(allowSecret bool) (Change, error)) (string, error) {
	c, err := plan(false)
	var secret *SecretError
	if errors.As(err, &secret) {
		switch l.cfg.Approver.Secret(secret.Path) {
		case Quit:
			return "", errQuit
		case No:
			return "", fmt.Errorf("%s is a secrets file; the user did not allow changing it", secret.Path)
		}
		c, err = plan(true)
	}
	if err != nil {
		return "", err
	}
	if string(c.Old) == string(c.New) && c.Existed {
		if c.Secret {
			return "", fmt.Errorf("%s was not changed", c.Rel)
		}
		return "no change: the file already has that content", nil
	}
	l.emit(Event{Type: EvDiff, Tool: act.Tool, Path: c.Rel, Text: c.Diff()})
	if l.cfg.DryRun {
		l.emit(Event{Type: EvDecision, Tool: act.Tool, Path: c.Rel, Decision: "dry-run: not written"})
		return "dry-run: the change was shown to the user but not applied", nil
	}
	var dec Decision
	var why string
	if c.Secret {
		dec, why = l.cfg.Approver.EditSecret(c.Rel)
	} else {
		dec, why = l.cfg.Approver.Edit(c.Rel)
	}
	l.emit(Event{Type: EvDecision, Tool: act.Tool, Path: c.Rel, Decision: string(dec) + " (" + why + ")"})
	switch dec {
	case Quit:
		return "", errQuit
	case No:
		return "The user denied this change (" + why + "). Do not retry the same change; adapt or explain.", nil
	}
	return l.apply(c)
}

func (l *loop) apply(c Change) (string, error) {
	backup, err := l.cfg.Tools.Apply(c)
	if err != nil {
		return "", err
	}
	l.cfg.Approver.Applied()
	ev := Event{Type: EvApplied, Path: c.Rel}
	if backup != "" {
		ev.Backup, ev.Restore = backup, RestoreHint(c.Abs, backup)
		l.res.Backups = append(l.res.Backups, c.Rel+": "+ev.Restore)
	}
	l.emit(ev)
	if !slices.Contains(l.res.Files, c.Rel) {
		l.res.Files = append(l.res.Files, c.Rel)
	}
	return fmt.Sprintf("Applied %s (%d bytes written).", c.Rel, len(c.New)), nil
}

func (l *loop) doRun(ctx context.Context, act Action) (string, error) {
	command := strings.TrimSpace(act.Command)
	if l.cfg.DryRun {
		l.emit(Event{Type: EvDecision, Tool: act.Tool, Command: command, Decision: "dry-run: not executed"})
		return "dry-run: the command was shown to the user but not executed", nil
	}
	dec, why := l.cfg.Approver.Command(command)
	l.emit(Event{Type: EvDecision, Tool: act.Tool, Command: command, Decision: string(dec) + " (" + why + ")"})
	switch dec {
	case Quit:
		return "", errQuit
	case No:
		return "The user denied this command (" + why + "). Do not retry it; adapt or explain.", nil
	}
	res := l.cfg.Tools.Run(ctx, command)
	l.res.Commands = append(l.res.Commands, command)
	l.emit(Event{Type: EvCommand, Command: command, Exit: &res.Exit, Millis: res.Duration.Milliseconds()})
	head := fmt.Sprintf("exit code %d", res.Exit)
	if res.TimedOut {
		head += fmt.Sprintf(" (killed after the %s timeout; %s)", l.cfg.Tools.timeout(), timeoutHint)
	}
	return head + "\n" + res.Output, nil
}
