//go:build unix

package agent

import (
	"bytes"
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestRunKillsBackgroundChildrenOfFinishedCommand(t *testing.T) {
	tl := newTestTools(t)
	res := tl.Run(t.Context(), "sleep 60 >/dev/null 2>&1 & echo $!")
	pid, err := strconv.Atoi(strings.TrimSpace(res.Output))
	if err != nil {
		t.Fatalf("output %q: %v", res.Output, err)
	}
	for range 50 {
		if !processAlive(pid) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
	t.Fatal("background child survived the command")
}

// processAlive reports whether pid is still running. A killed child whose
// parent already exited is reparented to PID 1; in a container whose PID 1
// does not reap (Docker without --init, some CI runners) it stays a zombie,
// which kill(pid, 0) still reports as present. A zombie has already died, so
// on Linux it counts as gone.
func processAlive(pid int) bool {
	if syscall.Kill(pid, 0) != nil {
		return false
	}
	stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return true // no procfs (macOS, BSD): kill(pid, 0) is all we have
	}
	// The state field follows the parenthesised command name.
	if i := bytes.LastIndexByte(stat, ')'); i >= 0 && i+2 < len(stat) {
		return stat[i+2] != 'Z'
	}
	return true
}
