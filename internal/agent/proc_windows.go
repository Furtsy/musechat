//go:build windows

package agent

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"time"
)

// taskkillTimeout bounds the helper that kills a process tree.
const taskkillTimeout = 5 * time.Second

// shellCommand sets the raw command line so cmd.exe sees the model's quotes
// untouched; Go's argument escaping would mangle them.
func shellCommand(ctx context.Context, command string) (*exec.Cmd, error) {
	sh, err := windowsShell(os.Getenv, os.Stat)
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, sh)
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `"` + sh + `" /d /s /c "` + command + `"`}
	cmd.Cancel = func() error {
		killTree(cmd)
		return nil
	}
	return cmd, nil
}

// directCommand runs a program directly, without cmd.exe.
func directCommand(ctx context.Context, prog string, args []string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, prog, args...)
	cmd.Cancel = func() error {
		killTree(cmd)
		return nil
	}
	return cmd
}

// killTree kills cmd and every process it started.
func killTree(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), taskkillTimeout)
	defer cancel()
	_ = exec.CommandContext(ctx, "taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid)).Run()
	_ = cmd.Process.Kill()
}

// killLeftovers is a no-op: without a job object the children of a finished
// process cannot be found safely.
func killLeftovers(*exec.Cmd) {}
