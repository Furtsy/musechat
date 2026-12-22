package tui

import (
	"io"
	"os"
	"path/filepath"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

// programOptions picks the Bubble Tea options. A dumb terminal gets neither
// the alternate screen nor mouse reporting, whatever the caller asked for.
func programOptions(altScreen, dumb bool) []tea.ProgramOption {
	if dumb {
		return nil
	}
	opts := []tea.ProgramOption{tea.WithMouseCellMotion()}
	if altScreen {
		opts = append(opts, tea.WithAltScreen())
	}
	return opts
}

// Run shows the full-screen UI until the user quits.
func Run(o Options, altScreen bool) (Result, error) {
	m := NewModel(o)
	opts := programOptions(altScreen, dumbTerminal(os.Getenv))
	if _, err := tea.NewProgram(m, opts...).Run(); err != nil {
		return Result{}, err
	}
	if !dumbTerminal(os.Getenv) && writerIsTerminal(os.Stdout) {
		_, _ = io.WriteString(os.Stdout, ansi.SetWindowTitle(restoredTitle()))
	}
	return m.Result(), nil
}

// restoredTitle is the terminal title left behind after quitting: the shell's
// name, like most terminals show by default.
func restoredTitle() string {
	if sh := filepath.Base(os.Getenv("SHELL")); sh != "." && sh != "/" {
		return sh
	}
	return "terminal"
}

// Snapshot renders one frame of the demo UI as ANSI text, without a
// terminal. The clock is pinned so the output is reproducible.
// It always uses 24-bit colour on a dark background, whatever the terminal
// reports, so the output is the same everywhere.
func Snapshot(width, height int, color bool) string {
	return snapshot(width, height, Options{Color: color, Profile: termenv.TrueColor})
}

// snapshot renders one demo frame with the given colour options.
func snapshot(width, height int, o Options) string {
	base := time.Date(2026, time.January, 15, 11, 26, 0, 0, time.Local)
	m := NewModel(Options{
		Backend: NewDemoBackend(base),
		Color:   o.Color,
		Profile: o.Profile,
		Light:   o.Light,
		Demo:    true,
		Now:     func() time.Time { return base },
	})
	m.SetSize(width, height)
	m.Update(m.loadInitial()())
	m.input.Blur()
	return m.View() + "\n"
}
