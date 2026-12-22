package cli

import (
	"strings"
	"testing"

	"github.com/Furtsy/musechat/internal/config"
)

func TestParseArgsAcceptsEmulateToolsFlag(t *testing.T) {
	f, err := parseArgs([]string{"serve", "--emulate-tools"})
	if err != nil {
		t.Fatal(err)
	}
	if !f.has("emulate-tools") {
		t.Fatal("--emulate-tools was not parsed as a bool flag")
	}
}

func TestEmulateToolsEnabledPrecedence(t *testing.T) {
	if emulateToolsEnabled(flags{values: map[string]string{}, bools: map[string]bool{}}) {
		t.Fatal("emulate-tools must default off")
	}
	if !emulateToolsEnabled(flags{values: map[string]string{}, bools: map[string]bool{"emulate-tools": true}}) {
		t.Fatal("--emulate-tools must enable emulation")
	}
	if !emulateToolsEnabled(flags{values: map[string]string{}, bools: map[string]bool{}, cfg: config.Config{ServeEmulateTools: true}}) {
		t.Fatal("serve_emulate_tools = true must enable emulation")
	}
	if emulateToolsEnabled(flags{values: map[string]string{}, bools: map[string]bool{}, cfg: config.Config{ServeEmulateTools: false}}) {
		t.Fatal("serve_emulate_tools = false must stay off")
	}
}

func TestAnnounceEmulateToolsNamesSetting(t *testing.T) {
	out := captureStderr(t, func() { announceEmulateTools() })
	if !strings.Contains(out, "emulate-tools") {
		t.Fatalf("announce output = %q", out)
	}
}

func TestServeHelpDocumentsEmulateTools(t *testing.T) {
	text := helpText(makePainter(false))
	for _, want := range []string{"--emulate-tools", "serve_emulate_tools"} {
		if !strings.Contains(text, want) {
			t.Errorf("overall help lacks %q", want)
		}
	}
	code, out, errOut := runIn(t, "serve", "--help")
	if code != exitOK || !strings.Contains(out, "--emulate-tools") || !strings.Contains(out, "serve_emulate_tools") {
		t.Fatalf("serve --help: code=%d out=%q stderr=%q", code, out, errOut)
	}
}
