package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// FuzzRenderMarkdown feeds arbitrary markdown through the renderer at widths
// 1..200. It asserts the renderer never panics and never emits a line wider
// than the effective width. renderMarkdown clamps narrow widths to
// minMarkdownWidth by design, so below that clamp the effective width applies;
// for widths >= minMarkdownWidth the effective width is the requested width.
func FuzzRenderMarkdown(f *testing.F) {
	seeds := []string{
		"",
		"plain text line\n",
		"# Heading one\n## Heading two\n###### Tiny heading\n",
		"- bullet\n  - nested bullet\n* star bullet\n",
		"1. numbered\n9. nine\n42. forty two\n",
		"```go\nfunc main() {\n\tfmt.Println(\"hi\")\n}\n```\n",
		"```go\nunclosed fence with a very long line " + strings.Repeat("x", 300) + "\n",
		"~~~\ntilde fence\n~~~\n",
		"| a | b |\n| --- | --- |\n| 1 | 2 |\n",
		"| broken | table\n| --- |\n" + strings.Repeat("|", 50) + "\n",
		"> quoted\n>> double quoted\n",
		"---\n\n***\n\n___\n",
		"[link](https://example.com) and bare https://example.com/x?y=1#z\n",
		"[empty]() [missing](\n",
		"CJK 中文宽字符 emoji 😄🎉👨‍👩‍👧‍👦 mixed with ascii\n",
		"combining a\u0301e\u0301 and zero\u200bwidth\n",
		"line\r\nwith CRLF\tand\ttabs\n",
		strings.Repeat("unbroken", 100),
		"\\*escaped\\* \\`code\\` \\[bracket\\] \\# heading\n",
		"######\n```\n-\n|\n>\n#\n",
		"\x1b[31mred\x1b[0m plain \x1b]8;;x\x1b\\link\x1b]8;;\x1b\\\n",
		strings.Repeat("#", 300) + "\n" + strings.Repeat(" salve 中文", 40),
	}
	widths := []int{1, 8, 9, 20, 80, 200}
	for _, seed := range seeds {
		for _, width := range widths {
			f.Add(seed, width)
		}
	}
	f.Fuzz(func(t *testing.T, src string, width int) {
		if width < 1 || width > 200 {
			t.Skip()
		}
		limit := max(width, minMarkdownWidth)
		lines := renderMarkdown(src, width, testStyles(false))
		for i, line := range lines {
			if w := ansi.StringWidth(line); w > limit {
				t.Fatalf("line %d is %d cells, limit %d (width %d): %q", i, w, limit, width, line)
			}
		}
	})
}
