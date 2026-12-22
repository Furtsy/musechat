package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/muesli/termenv"
)

// goldenCorpus covers every markdown construct the renderer understands.
var goldenCorpus = []struct{ name, src string }{
	{"headings", "# H1 title\n## H2 **bold** title\n### H3\n###### H6 with `code`\n#nospace\n"},
	{"paragraphs", "Plain paragraph with *italic*, **bold**, `code`, ***both*** and snake_case_word.\nSecond line\n\nAfter blank 2 * 3 * 4 and _under_ and __dunder__.\n"},
	{"lists", "- one\n- two with a very long line that should wrap around the narrow widths nicely and keep its hanging indent\n  - nested a\n    - nested deeper\n  - nested b\n* star\n+ plus\n\n1. first\n2. second\n   continuation line of second\n10) tenth\n"},
	{"fences", "```go\nfunc main() {\n\tfmt.Println(\"hello, a very long string literal that must be hard split somewhere\")\n}\n```\n\n~~~\ntilde\n~~~\n\n```\nunterminated fence 😄 中文字符"},
	{"tables", "| Column A | Column B |\n| --- | --- |\n| one | two |\n| longer cell content here | 中文 |\n"},
	{"quotes", "> quoted text that goes on for a while and should wrap at narrow widths\n> second quoted *line*\n\n> another\n"},
	{"rules", "above\n\n---\n\n***\n\n___\n\nbelow\n"},
	{"links", "[label](https://example.com/a/very/long/path) [same](same) [empty]() [bad](\nbare https://example.com/x?y=1#z. and (https://a.b/c).\n\\*escaped\\* \\`x\\`\n"},
	{"unicode", "CJK 条目 宽字符 日本語のテキストがここにあります 한국어 😄🎉 é combining ＡＢＣ fullwidth\n\n- 中文列表项目很长很长很长很长很长很长很长很长很长很长\n"},
	{"longline", longBenchLine(700) + "\n\n" + strings.Repeat("x", 300) + "\n\nURL " + strings.Repeat("a", 200) + "\n"},
	{"mixed", benchDoc(3 << 10)},
	{"edge", "\r\n\ttabbed\r\n   \n*unterminated emphasis\n**bold unterminated\n`unterminated code\n[x](y\n- \n-\n#\n> \n"},
}

func TestMarkdownGolden(t *testing.T) {
	themes := []struct {
		name    string
		color   bool
		profile termenv.Profile
		light   bool
	}{
		{"dark", true, termenv.TrueColor, false},
		{"light", true, termenv.TrueColor, true},
		{"plain", false, termenv.Ascii, false},
	}
	for _, th := range themes {
		st := newStylesFor(th.color, th.profile, th.light)
		for _, width := range []int{20, 40, 80, 120} {
			var b strings.Builder
			for _, c := range goldenCorpus {
				fmt.Fprintf(&b, "=== %s\n", c.name)
				for _, line := range renderMarkdown(c.src, width, &st) {
					fmt.Fprintf(&b, "%q\n", line)
				}
			}
			path := filepath.Join("testdata", "markdown_golden", fmt.Sprintf("%s_%d.golden", th.name, width))
			if os.Getenv("UPDATE_GOLDEN") != "" {
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
					t.Fatal(err)
				}
				continue
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if string(want) != b.String() {
				t.Errorf("%s: rendered output differs from golden", path)
			}
		}
	}
}
