package cli

import (
	"fmt"
	"os"
	"time"

	"github.com/Furtsy/musechat/internal/tui"
)

const (
	snapshotWidth  = 110
	snapshotHeight = 32
	minFrameSize   = 10
	maxFrameSize   = 400
)

// demoCommand runs the full-screen UI on sample data. It reads no state and
// writes no files.
func demoCommand(f flags) error {
	if f.has("snapshot") {
		return demoSnapshot(f)
	}
	// A dumb terminal cannot redraw the full-screen UI: print one plain frame.
	if tui.IsDumbTerminal() {
		return demoSnapshot(f)
	}
	if !isTTY(os.Stdin) || !isTTY(os.Stdout) {
		return usagef("musechat demo needs an interactive terminal; use `musechat demo --snapshot` to print one frame")
	}
	backend := tui.NewDemoBackend(time.Now())
	_, err := tui.Run(tuiOptions(backend, f, true), !f.has("no-clear"))
	return err
}

// demoSnapshot prints one frame as ANSI text, for screenshots.
func demoSnapshot(f flags) error {
	width, err := f.intInRange("width", minFrameSize, maxFrameSize, snapshotWidth)
	if err != nil {
		return err
	}
	height, err := f.intInRange("height", minFrameSize, maxFrameSize, snapshotHeight)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprint(os.Stdout, tui.Snapshot(width, height, useColor(f) && !f.has("json") && !tui.IsDumbTerminal()))
	return nil
}
