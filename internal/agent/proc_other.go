//go:build !unix && !windows

package agent

import (
	"context"
	"errors"
	"os/exec"
)

var errUnsupportedPlatform = errors.New("unsupported platform: musechat agent runs on Linux, macOS, BSD and Windows")

func shellCommand(context.Context, string) (*exec.Cmd, error) { return nil, errUnsupportedPlatform }

func directCommand(ctx context.Context, prog string, args []string) *exec.Cmd {
	return exec.CommandContext(ctx, prog, args...)
}

func killLeftovers(*exec.Cmd) {}

func checkStateDirOwner(string) error { return errUnsupportedPlatform }
