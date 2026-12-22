package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/muesli/termenv"
)

func TestPainterDowngradesAccentThroughProfile(t *testing.T) {
	if got := makePainterFor(termenv.TrueColor, false).paint("cyan", "x"); got != "\x1b[38;2;75;147;255mx\x1b[0m" {
		t.Errorf("true colour = %q", got)
	}
	got := makePainterFor(termenv.ANSI256, false).paint("cyan", "x")
	if strings.Contains(got, "38;2") || !strings.HasPrefix(got, "\x1b[38;5;") {
		t.Errorf("256 colour = %q", got)
	}
	got = makePainterFor(termenv.ANSI, false).paint("cyan", "x")
	if strings.Contains(got, "38;2") || strings.Contains(got, "38;5") || !strings.HasSuffix(got, "x\x1b[0m") {
		t.Errorf("16 colour = %q", got)
	}
	if got := makePainterFor(termenv.Ascii, false).paint("cyan", "x"); got != "x" {
		t.Errorf("ascii = %q", got)
	}
	if makePainterFor(termenv.TrueColor, true).paint("cyan", "x") == makePainterFor(termenv.TrueColor, false).paint("cyan", "x") {
		t.Error("light background keeps the dark accent")
	}
	if got := makePainterFor(termenv.ANSI256, false).paint("green", "x"); got != "\x1b[32mx\x1b[0m" {
		t.Errorf("basic colours must stay as they are: %q", got)
	}
	if got := makePainter(false).paint("cyan", "x"); got != "x" {
		t.Errorf("disabled painter = %q", got)
	}
}

func TestUseColorPrecedence(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	if useColor(flags{color: "always"}) {
		t.Error("NO_COLOR must override color=always")
	}
	t.Setenv("NO_COLOR", "")
	if !useColor(flags{color: "always"}) {
		t.Error("color=always should enable colour without NO_COLOR")
	}
	if useColor(flags{color: "never"}) {
		t.Error("color=never should disable colour")
	}
	if useColor(flags{color: "always", bools: map[string]bool{"no-color": true}}) {
		t.Error("--no-color must override color=always")
	}
	if !useColor(flags{}) {
		t.Error("auto colour should be allowed when nothing disables it")
	}
}

func TestReportErrorUsesJSONInConfigJSONMode(t *testing.T) {
	writeTestConfig(t, "format = \"json\"\n")
	out := captureStdout(t, func() {
		reportError(usagef("bad usage"), []string{"chat"})
	})
	var got jsonError
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("stdout is not a JSON error object: %q (%v)", out, err)
	}
	if got.Code != kindUsage || got.Error != "bad usage" {
		t.Fatalf("json error = %+v", got)
	}
}

func TestReportErrorFormatFlagOverridesConfigJSONMode(t *testing.T) {
	writeTestConfig(t, "format = \"json\"\n")
	var out, errOut string
	out = captureStdout(t, func() {
		errOut = captureStderr(t, func() {
			reportError(usagef("bad usage"), []string{"export", "--format", "text"})
		})
	})
	if out != "" {
		t.Fatalf("stdout = %q, want empty", out)
	}
	if errOut != "error: bad usage\n" {
		t.Fatalf("stderr = %q", errOut)
	}
}

func TestPrintJSONReportsMarshalErrorOnStderr(t *testing.T) {
	var errOut string
	out := captureStdout(t, func() {
		errOut = captureStderr(t, func() { printJSON(make(chan int)) })
	})

	if out != "" {
		t.Fatalf("stdout = %q, want empty", out)
	}
	if !strings.Contains(errOut, "error:") || !strings.Contains(errOut, "unsupported type") {
		t.Fatalf("stderr = %q", errOut)
	}
}

func TestPrintJSONLineReportsMarshalErrorOnStderr(t *testing.T) {
	var errOut string
	out := captureStdout(t, func() {
		errOut = captureStderr(t, func() { printJSONLine(make(chan int)) })
	})

	if out != "" {
		t.Fatalf("stdout = %q, want empty", out)
	}
	if !strings.Contains(errOut, "error:") || !strings.Contains(errOut, "unsupported type") {
		t.Fatalf("stderr = %q", errOut)
	}
}
