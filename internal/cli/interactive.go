package cli

import (
	"fmt"
	"os"

	"github.com/Furtsy/musechat/internal/chat"
	"github.com/Furtsy/musechat/internal/state"
	"github.com/Furtsy/musechat/internal/tui"
)

func tuiOptions(b tui.Backend, f flags, demo bool) tui.Options {
	color := useColor(f) && !f.has("json")
	opts := tui.Options{
		Backend:   b,
		Color:     color,
		Profile:   tui.DetectProfile(),
		Demo:      demo,
		NoHistory: !f.cfg.TUIHistoryEnabled(),
	}
	switch f.cfg.TUITheme {
	case "light":
		opts.Light = true
	case "dark":
		opts.Light = false
	default:
		if color {
			// Detect before the UI starts: the query talks to the terminal.
			opts.Light = !tui.DetectDarkBackground()
		}
	}
	return opts
}

func runInteractiveREPL(st *state.State, f flags, service *chat.Service) error {
	result, err := tui.Run(tuiOptions(&serviceBackend{st: st, service: service}, f, false), !f.has("no-clear"))
	if err != nil {
		return err
	}
	if result.Message != "" {
		_, _ = fmt.Fprintln(os.Stdout, result.Message)
	}
	if result.StateChanged {
		return errStateChanged
	}
	return errSkipSave
}
