package cli

import (
	"strings"
	"testing"
)

func TestMcpHelpDocumentsHTTPAndAuthFlags(t *testing.T) {
	text, ok := commandHelpText("mcp", makePainter(false))
	if !ok {
		t.Fatal("mcp help topic missing")
	}
	for _, want := range []string{"--http <host:port>", "--api-key <key>", "--api-key-file <file>", "MUSE_API_KEY", "--insecure-bind-any"} {
		if !strings.Contains(text, want) {
			t.Errorf("mcp help lacks %q:\n%s", want, text)
		}
	}
}

func TestSkillHelpMentionsAllActions(t *testing.T) {
	text, ok := commandHelpText("skill", makePainter(false))
	if !ok {
		t.Fatal("skill help topic missing")
	}
	for _, want := range []string{"print", "install", "path", "--dir"} {
		if !strings.Contains(text, want) {
			t.Errorf("skill help lacks %q:\n%s", want, text)
		}
	}
}

func TestCommandHelpTopicsAndFlags(t *testing.T) {
	cases := []struct {
		argv []string
		want []string
	}{
		{[]string{"help", "rename"}, []string{"musechat rename", "<chat> <title...>", "--json"}},
		{[]string{"delete", "--help"}, []string{"musechat delete", "--yes"}},
		{[]string{"search", "--help"}, []string{"musechat search", "--remote", "--dir", "--limit"}},
		{[]string{"export", "--help"}, []string{"musechat export", "--all", "--format", "--out", "--session"}},
		{[]string{"ask", "--help"}, []string{"musechat chat", "--stdin"}},
		{[]string{"config", "--help"}, []string{"musechat config", "--json"}},
		{[]string{"account", "--help"}, []string{"musechat account", "switch"}},
	}
	for _, tc := range cases {
		code, out, errOut := runIn(t, tc.argv...)
		if code != exitOK {
			t.Fatalf("%v: code=%d stderr=%q", tc.argv, code, errOut)
		}
		for _, want := range tc.want {
			if !strings.Contains(out, want) {
				t.Errorf("%v: help lacks %q:\n%s", tc.argv, want, out)
			}
		}
	}
	code, _, errOut := runIn(t, "help", "bogus")
	if code != exitUsage || !strings.Contains(errOut, "unknown command") {
		t.Fatalf("unknown help topic: code=%d stderr=%q", code, errOut)
	}
}

func TestOverallHelpDocumentsCommandFlags(t *testing.T) {
	text := helpText(makePainter(false))
	for _, want := range []string{
		"help [command]", "--format md|json|html", "--out <dir>", "--all", "--yes", "--remote", "--dir <folder>",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("help lacks %q", want)
		}
	}
}
