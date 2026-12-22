package tui

import (
	"strings"

	"github.com/muesli/termenv"
)

// RenderMarkdown renders a reply the way the chat view does (headings, lists,
// quotes, code blocks, emphasis, links), wrapped to width, for printing
// outside the full-screen UI. Without colour it still wraps and lays out
// blocks. Trailing padding is trimmed so the result can be printed as is.
func RenderMarkdown(src string, width int, color bool, profile termenv.Profile, light bool) string {
	st := newStylesFor(color, profile, light)
	lines := renderMarkdown(src, width, &st)
	for i, line := range lines {
		lines[i] = strings.TrimRight(line, " ")
	}
	return strings.Join(lines, "\n")
}
