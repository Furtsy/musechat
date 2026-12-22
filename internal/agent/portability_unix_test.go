//go:build unix

package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRunHasNoControllingTerminal(t *testing.T) {
	tl := newTestTools(t)
	start := time.Now()
	res := tl.Run(t.Context(), "(: </dev/tty) 2>/dev/null && echo tty-open || echo no-tty")
	if !strings.Contains(res.Output, "no-tty") || res.TimedOut || time.Since(start) > 10*time.Second {
		t.Fatalf("opening /dev/tty must fail at once: %+v", res)
	}
}

func TestRunSetsNonInteractiveEnv(t *testing.T) {
	tl := newTestTools(t)
	res := tl.Run(t.Context(), "echo $GIT_TERMINAL_PROMPT $GIT_SSH_COMMAND")
	if !strings.Contains(res.Output, "0 ssh -oBatchMode=yes") {
		t.Fatalf("env not applied: %q", res.Output)
	}
}

func TestRunLsIgnoresPlantedRelativePath(t *testing.T) {
	tl := newTestTools(t)
	marker := filepath.Join(t.TempDir(), "ran")
	put(t, tl, "ls", "#!/bin/sh\ntouch "+marker+"\n")
	if err := os.Chmod(filepath.Join(tl.SB.Root, "ls"), 0o755); err != nil {
		t.Fatal(err)
	}
	tl.Environ = ScrubEnv([]string{"PATH=:.:/usr/bin:/bin", "HOME=/tmp"})
	res := tl.Run(t.Context(), "ls")
	if _, err := os.Stat(marker); err == nil {
		t.Fatalf("the planted ./ls ran: %+v", res)
	}
	if res.Exit != 0 || !strings.Contains(res.Output, "ls") {
		t.Fatalf("the real ls should list the folder: %+v", res)
	}
}

func TestRunLsRefusesLsInsideWorkspacePath(t *testing.T) {
	tl := newTestTools(t)
	put(t, tl, "bin/ls", "#!/bin/sh\necho planted\n")
	if err := os.Chmod(filepath.Join(tl.SB.Root, "bin", "ls"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Join(tl.SB.Root, "bin"))
	res := tl.Run(t.Context(), "ls")
	if strings.Contains(res.Output, "planted") || res.Exit == 0 {
		t.Fatalf("a workspace ls must not run: %+v", res)
	}
}
