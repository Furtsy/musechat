//go:build unix

package agent

import (
	"context"
	"os"
	"os/exec"
	"syscall"
)

// shellCommand runs command through the system shell, found by absolute path.
func shellCommand(ctx context.Context, command string) (*exec.Cmd, error) {
	sh, err := unixShell(os.Stat)
	if err != nil {
		return nil, err
	}
	return ownGroup(ctx, exec.CommandContext(ctx, sh, "-c", command)), nil
}

// directCommand runs a program without a shell, in its own session.
func directCommand(ctx context.Context, prog string, args []string) *exec.Cmd {
	return ownGroup(ctx, exec.CommandContext(ctx, prog, args...))
}

// ownGroup starts cmd in a new session (Setsid): it leads its own process group
// and has no controlling terminal, so opening /dev/tty fails at once instead of
// stopping the command with SIGTTIN until the timeout. The context kills the
// whole group. exec calls Cancel before the process is reaped, so the group id
// cannot have been reused yet.
func ownGroup(_ context.Context, cmd *exec.Cmd) *exec.Cmd {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error {
		killTree(cmd)
		return nil
	}
	return cmd
}

// killTree kills the whole process group the shell started.
func killTree(cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		_ = cmd.Process.Kill()
	}
}

// killLeftovers kills background children a finished command left in its
// group. A process group id is not reused while any member is alive.
func killLeftovers(cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}
