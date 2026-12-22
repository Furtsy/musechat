package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

func TestRenderMarkdownForPlainOutput(t *testing.T) {
	src := "# Plan\n\n- **first** step\n- second step\n\n```go\nfmt.Println(1)\n```"
	got := RenderMarkdown(src, 40, true, termenv.TrueColor, false)
	plain := ansi.Strip(got)
	for _, want := range []string{"Plan", "first step", "second step", "fmt.Println(1)"} {
		if !strings.Contains(plain, want) {
			t.Errorf("missing %q in\n%s", want, plain)
		}
	}
	if strings.Contains(plain, "**") || strings.Contains(plain, "```") {
		t.Errorf("markdown syntax left in\n%s", plain)
	}
	for _, line := range strings.Split(got, "\n") {
		if ansi.StringWidth(line) > 40 {
			t.Errorf("line wider than 40: %q", ansi.Strip(line))
		}
	}
	if colorless := RenderMarkdown(src, 40, false, termenv.Ascii, false); strings.ContainsRune(colorless, '\x1b') {
		t.Errorf("colourless render has escapes: %q", colorless)
	}
}
