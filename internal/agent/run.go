package agent

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

const (
	maxRawOutput     = 1 << 20
	maxCommandOutput = 16 << 10
	waitDelay        = 3 * time.Second
)

// timeoutHint tells the model why a command may have hung.
const timeoutHint = "the command may have been waiting for input; commands cannot prompt"

// RunResult is the outcome of one shell command.
type RunResult struct {
	Output   string
	Exit     int
	TimedOut bool
	Canceled bool
	Duration time.Duration
}

// capBuffer keeps the first max bytes and counts the rest.
type capBuffer struct {
	mu      sync.Mutex
	buf     []byte
	max     int
	dropped int
}

func (b *capBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	room := b.max - len(b.buf)
	if room > len(p) {
		room = len(p)
	}
	if room > 0 {
		b.buf = append(b.buf, p[:room]...)
	}
	b.dropped += len(p) - max(room, 0)
	return len(p), nil
}

func (b *capBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	text := strings.ToValidUTF8(strings.ReplaceAll(string(b.buf), "\x00", ""), "?")
	if b.dropped > 0 {
		text += fmt.Sprintf("\n[%d more bytes not captured]", b.dropped)
	}
	return text
}

// capOutput keeps the start and the end of long output: failures are usually
// reported last. Credentials are masked first so a cut can never split one in
// a way that hides it from the redactor.
func capOutput(s string, limit int) string {
	s = Redact(s)
	if len(s) <= limit {
		return s
	}
	head, tail := limit/3, limit-limit/3
	return strings.ToValidUTF8(s[:head], "") + fmt.Sprintf("\n[... %d bytes omitted ...]\n", len(s)-limit) + strings.ToValidUTF8(s[len(s)-tail:], "")
}

// Run executes command through the platform shell in the workspace root. The
// process tree is killed on timeout or when ctx is cancelled.
func (t *Tools) Run(ctx context.Context, command string) RunResult {
	if ctx.Err() != nil {
		return RunResult{Output: "canceled before the command started", Exit: -1, Canceled: true}
	}
	runCtx, cancel := context.WithTimeout(ctx, t.timeout())
	defer cancel()
	cmd, err := t.command(runCtx, command)
	if err != nil {
		return RunResult{Output: "cannot start command: " + err.Error(), Exit: -1}
	}
	cmd.Dir = t.SB.Root
	cmd.Env = append(commandEnv(t.Environ, runtime.GOOS), cmd.Env...)
	out := &capBuffer{max: maxRawOutput}
	cmd.Stdout, cmd.Stderr = out, out
	cmd.WaitDelay = waitDelay
	start := time.Now()
	if err := cmd.Start(); err != nil {
		return RunResult{Output: "cannot start shell: " + err.Error(), Exit: -1}
	}
	_ = cmd.Wait()
	killLeftovers(cmd)
	res := RunResult{Canceled: ctx.Err() != nil}
	res.TimedOut = !res.Canceled && errors.Is(runCtx.Err(), context.DeadlineExceeded)
	res.Exit = -1
	if cmd.ProcessState != nil {
		res.Exit = cmd.ProcessState.ExitCode()
	}
	res.Duration = time.Since(start)
	res.Output = capOutput(out.String(), maxCommandOutput)
	return res
}

// command builds the process for a command line. Allowlisted git commands run
// without a shell through an absolute, verified git path with hardening flags;
// everything else goes through the platform shell. Env holds only additions to
// the usual command environment.
func (t *Tools) command(ctx context.Context, command string) (*exec.Cmd, error) {
	if args, ok := safeGitArgs(command, t.SB.Root); ok {
		git, err := t.lookPath("git")
		if err != nil {
			return nil, err
		}
		cmd := directCommand(ctx, git, args)
		cmd.Env = directGitEnv
		return cmd, nil
	}
	if name, args, ok := safeListArgs(command, runtime.GOOS); ok {
		p, err := t.lookPath(name)
		if err == nil {
			return directCommand(ctx, p, args), nil
		}
		// Not installed: fall back to the shell (with an absolute-only PATH).
		// Any other refusal, such as a planted program, stands.
		if !errors.Is(err, exec.ErrNotFound) {
			return nil, err
		}
	}
	return shellCommand(ctx, command)
}

// lookPath resolves a program to an absolute path and refuses one that lies
// inside the workspace, where the model (or a cloned repository) can plant it.
func (t *Tools) lookPath(name string) (string, error) {
	p, err := exec.LookPath(name)
	if err != nil {
		if errors.Is(err, exec.ErrDot) {
			return "", fmt.Errorf("%s resolves to the current directory; refusing to run it", name)
		}
		return "", err
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	if t.SB.contains(t.SB.Root, t.SB.realOrSelf(abs), true) || t.SB.contains(t.SB.Root, abs, true) {
		return "", fmt.Errorf("%s resolves inside the workspace; refusing to run it", name)
	}
	return abs, nil
}

func (t *Tools) timeout() time.Duration {
	if t.CommandTimeout > 0 {
		return t.CommandTimeout
	}
	return DefaultCommandTimeout
}
