// Package tui is the Muse terminal UI: the full-screen Bubble Tea chat (model,
// update, view files), the markdown renderer, a demo backend, and the small
// Theme used by the plain, non-TTY REPL.
package tui

import (
	"fmt"
	"strings"

	"github.com/muesli/termenv"
)

// Theme colours the plain REPL. Colours are converted to Profile (the zero
// value is 24-bit colour) so 256-colour terminals such as macOS Terminal.app
// get the nearest palette entry instead of a raw 24-bit escape. Light selects
// the colours made for white backgrounds.
type Theme struct {
	Color   bool
	Profile termenv.Profile
	Light   bool
}

// New creates a theme. The second argument is ignored.
func New(color, _ bool) *Theme {
	EnableConsole()
	theme := &Theme{Color: color}
	if color {
		theme.Profile = DetectProfile()
		theme.Light = !DetectDarkBackground()
	}
	return theme
}

// fgSGR returns the SGR parameters that set the foreground to hex in profile,
// or "" when the profile has no colour.
func fgSGR(profile termenv.Profile, hex string) string {
	return profile.Color(hex).Sequence(false)
}

// AccentSGR returns the escape sequence that switches to the Muse accent in
// profile, "" without colour. Callers that print their own ANSI use it so the
// colour is downgraded for 256 and 16-colour terminals.
func AccentSGR(profile termenv.Profile, light bool) string {
	hex := accentHex
	if light {
		hex = accentLightHex
	}
	if params := fgSGR(profile, hex); params != "" {
		return "\x1b[" + params + "m"
	}
	return ""
}

func (t *Theme) fg(hex, text string) string {
	if !t.Color || t.Profile == termenv.Ascii {
		return text
	}
	return "\x1b[" + fgSGR(t.Profile, hex) + "m" + text + "\x1b[0m"
}

func (t *Theme) Bold(text string) string {
	if !t.Color || t.Profile == termenv.Ascii {
		return text
	}
	return "\x1b[1m" + text + "\x1b[0m"
}

func (t *Theme) Dim(text string) string {
	if t.Light {
		return t.fg(mutedLightHex, text)
	}
	return t.fg(mutedHex, text)
}

func (t *Theme) AccentText(text string) string {
	if t.Light {
		return t.fg(accentLightHex, text)
	}
	return t.fg(accentHex, text)
}

// PlainHelp lists the commands the plain (non-TUI) REPL and the full-screen UI
// share, built from the same SlashCommands list as the menu and /help.
func (t *Theme) PlainHelp() string {
	out := []string{t.Bold(t.AccentText("commands"))}
	for _, c := range SlashCommands {
		out = append(out, "  "+t.AccentText(fmt.Sprintf("%-*s", menuNameCol, c.Name))+t.Dim(c.Desc))
	}
	out = append(out, "", t.Dim("Just type a message to talk to Muse."))
	return strings.Join(out, "\n")
}
