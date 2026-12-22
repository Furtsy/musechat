package agent

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func echoEnvCmd() string {
	if runtime.GOOS == "windows" {
		return "echo v=%MUSE_TEST_SECRET%"
	}
	return `echo v=$MUSE_TEST_SECRET`
}

func sleepCmd() string {
	if runtime.GOOS == "windows" {
		return "ping -n 30 127.0.0.1 > nul"
	}
	return "sleep 30"
}

func TestRunCapturesOutputAndExit(t *testing.T) {
	tl := newTestTools(t)
	res := tl.Run(t.Context(), "echo hello && exit 3")
	if res.Exit != 3 || !strings.Contains(res.Output, "hello") || res.TimedOut {
		t.Fatalf("%+v", res)
	}
	if res = tl.Run(t.Context(), "echo ok"); res.Exit != 0 {
		t.Fatalf("%+v", res)
	}
}

func TestRunUsesRootAsCwd(t *testing.T) {
	tl := newTestTools(t)
	put(t, tl, "marker.txt", "x")
	cmd := "ls"
	if runtime.GOOS == "windows" {
		cmd = "dir /b"
	}
	if res := tl.Run(t.Context(), cmd); !strings.Contains(res.Output, "marker.txt") {
		t.Fatalf("cwd is not the root: %q", res.Output)
	}
}

func TestRunScrubbedEnvironment(t *testing.T) {
	t.Setenv("MUSE_TEST_SECRET", "hunter2")
	tl := newTestTools(t)
	res := tl.Run(t.Context(), echoEnvCmd())
	if strings.Contains(res.Output, "hunter2") {
		t.Fatalf("secret leaked into the command environment: %q", res.Output)
	}
	tl.Environ = os.Environ()
	if res = tl.Run(t.Context(), echoEnvCmd()); !strings.Contains(res.Output, "hunter2") {
		t.Skipf("environment propagation unavailable here: %q", res.Output)
	}
}

func TestRunTimeoutKillsProcessTree(t *testing.T) {
	tl := newTestTools(t)
	tl.CommandTimeout = 400 * time.Millisecond
	start := time.Now()
	res := tl.Run(t.Context(), sleepCmd())
	elapsed := time.Since(start)
	if !res.TimedOut {
		t.Fatalf("expected a timeout: %+v", res)
	}
	if elapsed > waitDelay {
		t.Fatalf("took %v: the process tree was not killed promptly", elapsed)
	}
}

func TestRunCancelKillsProcess(t *testing.T) {
	tl := newTestTools(t)
	ctx, cancel := contextWithTimeout(t, 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	res := tl.Run(ctx, sleepCmd())
	if !res.Canceled || time.Since(start) > waitDelay {
		t.Fatalf("%+v after %v", res, time.Since(start))
	}
}

func TestCapOutput(t *testing.T) {
	long := strings.Repeat("a", 100) + strings.Repeat("b", 100)
	got := capOutput(long, 60)
	if !strings.Contains(got, "omitted") || !strings.HasPrefix(got, "aaa") || !strings.HasSuffix(got, "bbb") {
		t.Errorf("%q", got)
	}
	if capOutput("short", 60) != "short" {
		t.Error("short output must pass through")
	}
}

func TestRunCanceledBeforeStartDoesNotStart(t *testing.T) {
	tl := newTestTools(t)
	ctx, cancel := contextWithTimeout(t, time.Minute)
	cancel()
	res := tl.Run(ctx, "echo hi > ran.txt")
	if !res.Canceled {
		t.Fatalf("result: %+v", res)
	}
	if _, err := os.Stat(filepath.Join(tl.SB.Root, "ran.txt")); err == nil {
		t.Fatal("command ran although ctx was already canceled")
	}
}
