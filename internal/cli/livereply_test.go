package cli

import (
	"strings"
	"sync"
	"testing"
)

func TestLiveReplyStreamsOnlyNewText(t *testing.T) {
	var out, errOut strings.Builder
	l := newLiveReply(&out, &errOut, "muse: ", false)
	l.partial("Hel")
	l.partial("Hello")
	l.partial("Hello") // a repeated poll prints nothing
	l.partial("Hello, world")
	l.finish("Hello, world!")
	if got, want := out.String(), "muse: Hello, world!\n"; got != want {
		t.Fatalf("out = %q, want %q", got, want)
	}
	if errOut.Len() != 0 {
		t.Fatalf("stderr written without a spinner: %q", errOut.String())
	}
}

func TestLiveReplyFinalOnly(t *testing.T) {
	var out, errOut strings.Builder
	l := newLiveReply(&out, &errOut, "muse: ", false)
	l.finish("  just the answer \n")
	if got := out.String(); got != "muse: just the answer\n" {
		t.Fatalf("out = %q", got)
	}
}

func TestLiveReplyRewriteReprintsFinal(t *testing.T) {
	var out, errOut strings.Builder
	l := newLiveReply(&out, &errOut, "muse: ", false)
	l.partial("Draft one")
	l.partial("Completely new") // rewritten: stop streaming
	l.partial("Completely new text")
	l.finish("Completely new text.")
	got := out.String()
	if !strings.HasPrefix(got, "muse: Draft one\n") || !strings.HasSuffix(got, "muse: Completely new text.\n") || strings.Contains(got, "Draft oneCompletely") {
		t.Fatalf("out = %q", got)
	}
}

func TestLiveReplySanitizesControlSequences(t *testing.T) {
	var out, errOut strings.Builder
	l := newLiveReply(&out, &errOut, "muse: ", false)
	l.partial("safe\x1b[2Jtext")
	l.finish("safe\x1b[2Jtext")
	if strings.ContainsRune(out.String(), '\x1b') {
		t.Fatalf("escape reached the terminal: %q", out.String())
	}
}

func TestLiveReplySpinnerIsErased(t *testing.T) {
	var out, errOut syncBuilder
	l := newLiveReply(&out, &errOut, "muse: ", true)
	l.startSpinner()
	l.partial("hi")
	l.finish("hi")
	if !strings.Contains(errOut.String(), "waiting for Muse") || !strings.HasSuffix(errOut.String(), "\r\x1b[K") {
		t.Fatalf("stderr = %q", errOut.String())
	}
	if out.String() != "muse: hi\n" {
		t.Fatalf("out = %q", out.String())
	}
}

func TestLiveReplyAbortEndsLine(t *testing.T) {
	var out, errOut syncBuilder
	l := newLiveReply(&out, &errOut, "muse: ", true)
	l.startSpinner()
	l.partial("half")
	l.abort()
	if out.String() != "muse: half\n" {
		t.Fatalf("out = %q", out.String())
	}
}

// syncBuilder is a strings.Builder safe for the spinner goroutine.
type syncBuilder struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *syncBuilder) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuilder) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func fakeRender(text string, _ int) string {
	return "RENDERED(" + strings.ReplaceAll(text, "\n", "|") + ")"
}

func TestLiveReplyReRendersMarkdownInPlace(t *testing.T) {
	var out, errOut strings.Builder
	l := newLiveReply(&out, &errOut, "muse: ", false)
	l.render = fakeRender
	l.size = func() (int, int) { return 40, 30 }
	l.partial("- one")
	l.finish("- one\n- two")
	got := out.String()
	// Two raw rows ("muse: - one", "- two"): move up one row and clear.
	if !strings.Contains(got, "\r\x1b[1A\x1b[J") || !strings.HasSuffix(got, "muse: \nRENDERED(- one|- two)\n") {
		t.Fatalf("out = %q", got)
	}
}

func TestLiveReplyKeepsProseRaw(t *testing.T) {
	var out, errOut strings.Builder
	l := newLiveReply(&out, &errOut, "muse: ", false)
	l.render = fakeRender
	l.size = func() (int, int) { return 40, 30 }
	l.partial("Plain answer")
	l.finish("Plain answer, nothing to format.")
	if got := out.String(); got != "muse: Plain answer, nothing to format.\n" {
		t.Fatalf("out = %q", got)
	}
}

func TestLiveReplySkipsReRenderWhenScrolledAway(t *testing.T) {
	var out, errOut strings.Builder
	l := newLiveReply(&out, &errOut, "muse: ", false)
	l.render = fakeRender
	l.size = func() (int, int) { return 40, 3 }
	reply := "# Title\n" + strings.Repeat("line\n", 10)
	l.partial(reply)
	l.finish(reply)
	if got := out.String(); strings.Contains(got, "RENDERED") || strings.Contains(got, "\x1b[") {
		t.Fatalf("must not erase rows that scrolled away: %q", got)
	}
}

func TestLiveReplyRendersWhenOnlyFinalArrives(t *testing.T) {
	var out, errOut strings.Builder
	l := newLiveReply(&out, &errOut, "muse: ", false)
	l.render = fakeRender
	l.size = func() (int, int) { return 80, 24 }
	l.finish("```go\nx\n```")
	if got := out.String(); got != "muse: \nRENDERED(```go|x|```)\n" {
		t.Fatalf("out = %q", got)
	}
}

func TestScreenRows(t *testing.T) {
	for _, tc := range []struct {
		text  string
		width int
		want  int
	}{
		{"", 10, 1},
		{"abc", 10, 1},
		{strings.Repeat("x", 10), 10, 1},
		{strings.Repeat("x", 11), 10, 2},
		{"a\nb\n", 10, 3},
		{"şğüö", 2, 2},
	} {
		if got := screenRows(tc.text, tc.width); got != tc.want {
			t.Errorf("screenRows(%q, %d) = %d, want %d", tc.text, tc.width, got, tc.want)
		}
	}
}

func TestLooksLikeMarkdown(t *testing.T) {
	for text, want := range map[string]bool{
		"Just a sentence.":            false,
		"Costs 3.5 dollars.":          false,
		"1. first\n2. second":         true,
		"- item":                      true,
		"Use `go test` and `go vet`.": true,
		"**bold** claim":              true,
		"## Heading":                  true,
		"```\ncode\n```":              true,
	} {
		if got := looksLikeMarkdown(text); got != want {
			t.Errorf("looksLikeMarkdown(%q) = %v, want %v", text, got, want)
		}
	}
}
