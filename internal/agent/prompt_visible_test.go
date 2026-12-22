package agent

import (
	"io"
	"strings"
	"testing"
)

func TestMultilineCommandsAreRefused(t *testing.T) {
	for _, c := range []string{"echo a\nrm -rf .", "echo a\rrm", "echo a\x00b"} {
		a := &Approver{In: approverReader("y\n"), Out: io.Discard, Interactive: true, Allow: []string{c}}
		if dec, why := a.Command(c); dec != No || !strings.Contains(why, "single line") {
			t.Errorf("Command(%q) = %s %q", c, dec, why)
		}
		if got := decisionLine(Event{Tool: ToolRun, Command: c, Decision: "no"}); strings.ContainsAny(got, "\n\r\x00") {
			t.Errorf("the log line can be forged: %q", got)
		}
	}
}

func TestCommandPromptShowsHiddenCharacters(t *testing.T) {
	var out strings.Builder
	a := &Approver{In: approverReader("n\nn\n"), Out: &out, Interactive: true}
	a.Command("echo çğıöşü İ 日本 a\u202eb\u200bc\x1bd\u3164e\u2028f\ufe0fg")
	got := out.String()
	for _, want := range []string{"çğıöşü İ 日本", "a<U+202E>b<U+200B>c<U+001B>d<U+3164>e<U+2028>f<U+FE0F>g"} {
		if !strings.Contains(got, want) {
			t.Errorf("prompt lacks %q: %q", want, got)
		}
	}
	if strings.Contains(got, "Warning") {
		t.Errorf("no warning expected: %q", got)
	}
	out.Reset()
	a.Command("echo hi" + strings.Repeat(" ", 200) + "; rm -rf .")
	if !strings.Contains(out.String(), "Warning") {
		t.Errorf("no whitespace warning: %q", out.String())
	}
}

func TestDiffPreviewShowsHiddenCharacters(t *testing.T) {
	var out strings.Builder
	plain := func(_, s string) string { return s }
	HumanSink(&out, plain)(Event{Type: EvDiff, Text: UnifiedDiff("a.go", "x\n", "\tif a\u202e\u2066 // ş\x1b[2K\r\n")})
	if want := "+\tif a<U+202E><U+2066> // ş<U+001B>[2K<CR>\n"; !strings.Contains(out.String(), want) {
		t.Errorf("diff = %q, want %q", out.String(), want)
	}
}
