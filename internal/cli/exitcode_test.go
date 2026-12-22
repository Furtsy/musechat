package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strings"
	"testing"

	"github.com/Furtsy/musechat/internal/hatch"
)

func TestClassify(t *testing.T) {
	cases := []struct {
		name string
		err  error
		code int
		kind string
	}{
		{"nil", nil, exitOK, ""},
		{"plain", errors.New("boom"), exitRuntime, kindRuntime},
		{"usage", usagef("bad"), exitUsage, kindUsage},
		{"wrapped usage", fmt.Errorf("x: %w", usagef("bad")), exitUsage, kindUsage},
		{"session invalid", hatch.ErrSessionInvalid, exitAuth, kindAuth},
		{"not logged in", fmt.Errorf("w: %w", hatch.ErrNotLoggedIn), exitAuth, kindAuth},
		{"http 401", &hatch.HTTPError{Status: 401}, exitAuth, kindAuth},
		{"http 500", &hatch.HTTPError{Status: 500}, exitRuntime, kindRuntime},
		{"hatch timeout", &hatch.TimeoutError{Message: "slow"}, exitNetwork, kindTimeout},
		{"deadline", fmt.Errorf("w: %w", context.DeadlineExceeded), exitNetwork, kindTimeout},
		{"net error", &url.Error{Op: "Get", URL: "https://x", Err: &net.OpError{Op: "dial", Err: errors.New("refused")}}, exitNetwork, kindNetwork},
		{"unexpected eof", io.ErrUnexpectedEOF, exitNetwork, kindNetwork},
		{"canceled", fmt.Errorf("w: %w", context.Canceled), exitInterrupt, kindInterrupted},
	}
	for _, tc := range cases {
		code, kind := classify(tc.err)
		if code != tc.code || kind != tc.kind {
			t.Errorf("%s: got (%d, %q), want (%d, %q)", tc.name, code, kind, tc.code, tc.kind)
		}
	}
}

func TestParseErrorsAreUsageErrors(t *testing.T) {
	for _, args := range [][]string{{"--nope"}, {"-x"}, {"--timeout"}, {"--json=1"}} {
		_, err := parseArgs(args)
		if code, _ := classify(err); code != exitUsage {
			t.Errorf("%v: code %d, want %d", args, code, exitUsage)
		}
	}
}

func TestUnknownCommandIsUsageError(t *testing.T) {
	code, err := runCommand("nope", nil, flags{}, makePainter(false), func(string, string) {})
	if code != exitUsage || err == nil {
		t.Fatalf("got (%d, %v)", code, err)
	}
}

func TestReadStdinPrompt(t *testing.T) {
	got, err := readStdinPrompt(strings.NewReader("diff body\n\n"), []string{"write", "a", "title"})
	if err != nil || got != "diff body\n\nwrite a title" {
		t.Fatalf("got %q, %v", got, err)
	}
	if got, _ := readStdinPrompt(strings.NewReader("only stdin\n"), nil); got != "only stdin" {
		t.Fatalf("stdin only: %q", got)
	}
	if got, _ := readStdinPrompt(strings.NewReader("  \n"), []string{"hi"}); got != "hi" {
		t.Fatalf("empty stdin: %q", got)
	}
	if got, _ := readStdinPrompt(strings.NewReader(""), nil); got != "" {
		t.Fatalf("nothing: %q", got)
	}
}

func TestReadStdinPromptCap(t *testing.T) {
	_, err := readStdinPrompt(strings.NewReader(strings.Repeat("a", maxStdinPromptBytes+1)), nil)
	if code, _ := classify(err); code != exitUsage {
		t.Fatalf("oversized stdin: %v", err)
	}
	if _, err := readStdinPrompt(strings.NewReader(strings.Repeat("a", maxStdinPromptBytes)), nil); err != nil {
		t.Fatalf("exact cap rejected: %v", err)
	}
}

func TestRawFlagParsing(t *testing.T) {
	for _, arg := range []string{"-r", "--raw"} {
		f, err := parseArgs([]string{"ask", arg, "hi"})
		if err != nil || !f.has("raw") {
			t.Fatalf("%s: %v %#v", arg, err, f)
		}
	}
}

func TestUsageErrorKeepsWrappedCause(t *testing.T) {
	cause := errors.New("bad bind address")
	err := usagef("%w", cause)
	if !errors.Is(err, cause) {
		t.Fatal("usage error dropped its cause")
	}
	if code, _ := classify(err); code != exitUsage {
		t.Fatalf("code = %d", code)
	}
	if code, _ := classify(usagef("unknown sign-in choice %q", "9")); code != exitUsage {
		t.Fatalf("sign-in choice error code = %d, want %d", code, exitUsage)
	}
}
