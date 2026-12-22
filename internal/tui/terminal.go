package tui

import (
	"os"
	"strconv"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

// EnableConsole prepares the Windows console for UTF-8/ANSI output.
func EnableConsole() { enableVT() }

// DetectProfile reports the colour depth of stdout.
func DetectProfile() termenv.Profile {
	return lipgloss.NewRenderer(os.Stdout).ColorProfile()
}

// DetectDarkBackground reports whether the terminal background is dark. MUSE_BACKGROUND
// (light or dark) overrides it; otherwise termenv asks the terminal (COLORFGBG
// first, then an OSC 11 query) and assumes dark when it cannot tell. It may
// query the terminal, so call it before the UI starts, never while it runs.
func DetectDarkBackground() bool {
	if dark, ok := backgroundFromEnv(os.Getenv); ok {
		return dark
	}
	return termenv.NewOutput(os.Stdout).HasDarkBackground()
}

// LightBackgroundHint guesses a light background from the environment alone
// (MUSE_BACKGROUND, then COLORFGBG). It never queries the terminal, so plain
// commands can call it; an unknown background counts as dark.
func LightBackgroundHint() bool {
	if dark, ok := backgroundFromEnv(os.Getenv); ok {
		return !dark
	}
	return lightFromColorFgBg(os.Getenv("COLORFGBG"))
}

// lightFromColorFgBg reads COLORFGBG ("15;0" is white on black): the last
// field is the background colour index; 0-6 and 8 are dark.
func lightFromColorFgBg(value string) bool {
	parts := strings.Split(value, ";")
	index, err := strconv.Atoi(parts[len(parts)-1])
	if value == "" || err != nil {
		return false
	}
	return index > 6 && index != 8
}

// backgroundFromEnv reads MUSE_BACKGROUND=light|dark.
func backgroundFromEnv(getenv func(string) string) (dark, ok bool) {
	switch strings.ToLower(strings.TrimSpace(getenv("MUSE_BACKGROUND"))) {
	case "light":
		return false, true
	case "dark":
		return true, true
	}
	return false, false
}

// IsDumbTerminal reports TERM=dumb in the environment.
func IsDumbTerminal() bool { return dumbTerminal(os.Getenv) }

// dumbTerminal reports TERM=dumb: no cursor addressing, so no alt screen or mouse.
func dumbTerminal(getenv func(string) string) bool {
	return getenv("TERM") == "dumb"
}
