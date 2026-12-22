package tui

import (
	"math/rand"
	"regexp"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

var underlined = regexp.MustCompile("\x1b\\[(?:[0-9;]*;)?4(?:;|m)")

func testStyles(color bool) *styles {
	st := newStylesFor(color, termenv.TrueColor, false)
	return &st
}

// plainLines strips ANSI and trailing padding so tests compare visible text.
func plainLines(lines []string) []string {
	out := make([]string, len(lines))
	for i, line := range lines {
		out[i] = strings.TrimRight(ansi.Strip(line), " ")
	}
	return out
}

func TestRenderMarkdownTable(t *testing.T) {
	tests := []struct {
		name  string
		src   string
		width int
		want  []string
	}{
		{"wrap", "hello world foo bar", 10, []string{"hello", "world foo", "bar"}},
		{"inline marks removed", "**bold** and *it* and `code` and __b__ and _i_", 60, []string{"bold and it and code and b and i"}},
		{"heading", "# Title\n\ntext", 20, []string{"Title", "", "text"}},
		{"heading after text", "intro\n## Next", 20, []string{"intro", "", "Next"}},
		{"bullets", "- one\n* two\n+ three", 20, []string{"• one", "• two", "• three"}},
		{"ordered", "1. first\n2. second\n10) tenth", 20, []string{"1. first", "2. second", "10) tenth"}},
		{"nested lists", "- a\n  - b\n    - c\n- d", 20, []string{"• a", "  ◦ b", "    ▪ c", "• d"}},
		{"nested ordered under bullet", "- a\n  1. x\n  2. y", 20, []string{"• a", "  1. x", "  2. y"}},
		{"hanging indent", "- aaa bbb ccc", 8, []string{"• aaa", "  bbb", "  ccc"}},
		{"item continuation", "- first\n  more text\n- second", 30, []string{"• first", "  more text", "• second"}},
		{"code fence", "```go\nfmt.Println(1)\n```", 30, []string{"▎ go", "▎ fmt.Println(1)"}},
		{"code between text", "a\n```\nx\n```\nb", 30, []string{"a", "", "▎ x", "", "b"}},
		{"unterminated fence", "```\nabc", 30, []string{"▎ abc"}},
		{"long code line splits", "```\nabcdefghijklmnop\n```", 12, []string{"▎ abcdefghi", "▎ jklmnop"}},
		{"blockquote", "> quote me\n> twice", 30, []string{"▎ quote me", "▎ twice"}},
		{"link", "[site](https://x.io) ok", 40, []string{"site (https://x.io) ok"}},
		{"link label is url", "[https://x.io](https://x.io)", 40, []string{"https://x.io"}},
		{"bare url", "see https://x.io/a.", 40, []string{"see https://x.io/a."}},
		{"cjk wraps by cell", "你好世界你好", 8, []string{"你好世界", "你好"}},
		{"cjk mixed", "abc你好世", 8, []string{"abc你好", "世"}},
		{"rule", "---", 10, []string{"──────────"}},
		{"long word", "abcdefghij", 8, []string{"abcdefgh", "ij"}},
		{"escapes", `\*not italic\*`, 30, []string{"*not italic*"}},
		{"crlf and tabs", "a\r\n\r\nb", 20, []string{"a", "", "b"}},
		{"blank only", "\n \n", 20, nil},
		{"empty", "", 20, nil},
		{"unterminated bold", "**bold", 20, []string{"**bold"}},
		{"unterminated italic", "*a b", 20, []string{"*a b"}},
		{"unterminated code", "`code", 20, []string{"`code"}},
		{"unterminated link", "[x](y", 20, []string{"[x](y"}},
		{"lone markers", "** __ `` []()", 20, []string{"** __ `` []()"}},
		{"snake case", "snake_case_name", 30, []string{"snake_case_name"}},
		{"spaced stars", "2 * 3 * 4", 30, []string{"2 * 3 * 4"}},
	}
	for _, color := range []bool{false, true} {
		st := testStyles(color)
		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				got := renderMarkdown(tc.src, tc.width, st)
				plain := plainLines(got)
				if strings.Join(plain, "\n") != strings.Join(tc.want, "\n") {
					t.Fatalf("color=%v\n got %q\nwant %q", color, plain, tc.want)
				}
				for _, line := range got {
					if w := ansi.StringWidth(line); w > tc.width {
						t.Fatalf("line %q is %d cells, limit %d", line, w, tc.width)
					}
				}
			})
		}
	}
}

func TestRenderMarkdownStylesWithColor(t *testing.T) {
	got := strings.Join(renderMarkdown("**bold** `code` [l](https://x.io)", 60, testStyles(true)), "\n")
	if !strings.Contains(got, "\x1b[") {
		t.Fatalf("color output has no escapes: %q", got)
	}
	if !underlined.MatchString(got) {
		t.Fatalf("link is not underlined: %q", got)
	}
	plain := strings.Join(renderMarkdown("**bold** `code`", 60, testStyles(false)), "\n")
	if strings.Contains(plain, "\x1b[") {
		t.Fatalf("plain output has escapes: %q", plain)
	}
}

func TestRenderMarkdownNeverPanicsOrOverflows(t *testing.T) {
	alphabet := []string{"*", "_", "`", "[", "]", "(", ")", "#", ">", "-", "+", "1.", " ", "\n", "  ", "a", "word", "你", "好", "```", "http://x", "\\", "😀", "\t"}
	rng := rand.New(rand.NewSource(7))
	st := testStyles(true)
	for range 400 {
		var b strings.Builder
		for range rng.Intn(40) {
			b.WriteString(alphabet[rng.Intn(len(alphabet))])
		}
		width := 8 + rng.Intn(40)
		for _, line := range renderMarkdown(b.String(), width, st) {
			if w := ansi.StringWidth(line); w > width {
				t.Fatalf("input %q width %d: line %q is %d cells", b.String(), width, line, w)
			}
		}
	}
}

func TestWrapPlainKeepsBlankLines(t *testing.T) {
	got := wrapPlain("ab cd\n\nef", 4)
	if strings.Join(got, "|") != "ab|cd||ef" {
		t.Fatalf("wrapPlain = %q", got)
	}
}
