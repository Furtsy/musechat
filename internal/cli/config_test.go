package cli

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Furtsy/musechat/internal/config"
	"github.com/Furtsy/musechat/internal/state"
)

func writeTestConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MUSE_CONFIG", path)
	return path
}

func TestConfigShowJSONPrintsEffectiveConfig(t *testing.T) {
	path := writeTestConfig(t, `
format = "text"
color = "never"
serve_addr = "127.0.0.1:9999"
serve_queue_wait = "30s"
serve_emulate_tools = true
serve_api_key_file = "/tmp/muse-key"
request_timeout = "120s"
startup_retry = "50s"
tui_theme = "dark"
browser = "firefox"
region = "eu"
proxy = "http://user:secret@127.0.0.1:8080"

[agent]
max_steps = 7
command_timeout = "15s"
audit = true
auto_edits = true
allow_commands = ["git status"]
`)
	code, out, errOut := runIn(t, "config", "show", "--json")
	if code != exitOK {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, out, errOut)
	}
	var got configView
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("config show --json output is not JSON: %q (%v)", out, err)
	}
	if got.Path != path || !got.Exists || got.StateDir == "" {
		t.Fatalf("path/state fields = %+v", got)
	}
	if got.Format != "text" || got.Color != "never" || got.ServeAddr != "127.0.0.1:9999" {
		t.Errorf("basic fields = %+v", got)
	}
	if got.ServeQueueWait != "30s" || got.RequestTimeout != "2m0s" || got.StartupRetry != "50s" || got.TUITheme != "dark" {
		t.Errorf("duration/theme fields = %+v", got)
	}
	if !got.EmulateTools {
		t.Errorf("serve_emulate_tools not reflected in JSON: %+v", got)
	}
	if got.Browser != "firefox" || got.Region != "eu" || got.ServeAPIKeyFile != "/tmp/muse-key" {
		t.Errorf("optional fields = %+v", got)
	}
	if strings.Contains(got.Proxy, "secret") || !strings.HasPrefix(got.Proxy, "http://") {
		t.Errorf("proxy = %q, want redacted http URL", got.Proxy)
	}
	if got.Agent == nil || got.Agent.MaxSteps != 7 || got.Agent.CommandTimeout != "15s" || !got.Agent.Audit || !got.Agent.AutoEdits {
		t.Errorf("agent = %+v", got.Agent)
	}
	if !got.TUIHistory {
		t.Errorf("tui_history default not reflected in JSON: %+v", got)
	}
	if len(got.Agent.AllowCommands) != 1 || got.Agent.AllowCommands[0] != "git status" {
		t.Errorf("agent allow = %#v", got.Agent.AllowCommands)
	}
}

func TestConfigShowUsesJSONFromConfigFormat(t *testing.T) {
	writeTestConfig(t, "format = \"json\"\n")
	code, out, errOut := runIn(t, "config", "show")
	if code != exitOK {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, out, errOut)
	}
	var got configView
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("config show with format=json is not JSON: %q (%v)", out, err)
	}
	if got.Format != "json" {
		t.Fatalf("format = %q", got.Format)
	}
}

func TestConfigShowIncludesAgentSectionForAnyAgentKey(t *testing.T) {
	cases := []struct {
		name string
		toml string
		want string
	}{
		{"audit only", "[agent]\naudit = true\n", "audit true"},
		{"auto_edits only", "[agent]\nauto_edits = true\n", "auto-edits true"},
		{"allow_safe_commands only", "[agent]\nallow_safe_commands = true\n", "safe commands true"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			writeTestConfig(t, tc.toml)
			t.Setenv("MUSE_STATE_DIR", t.TempDir())
			var err error
			out := captureStdout(t, func() { err = showConfig() })
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out, "Agent:") || !strings.Contains(out, tc.want) {
				t.Fatalf("output lacks agent setting %q:\n%s", tc.want, out)
			}
			if !strings.Contains(out, "max 25 steps") {
				t.Errorf("agent section does not show the effective default max steps:\n%s", out)
			}
		})
	}
}

func TestConfigShowPrintsEmulateToolsLine(t *testing.T) {
	for _, tc := range []struct {
		toml string
		want string
	}{
		{"", "Emulate tools: false\n"},
		{"serve_emulate_tools = true\n", "Emulate tools: true\n"},
	} {
		writeTestConfig(t, tc.toml)
		t.Setenv("MUSE_STATE_DIR", t.TempDir())
		var err error
		out := captureStdout(t, func() { err = showConfig() })
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out, tc.want) {
			t.Errorf("output missing %q:\n%s", tc.want, out)
		}
	}
}

func TestConfigCommandPathFileAndInit(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	configPath := filepath.Join(t.TempDir(), "nested", "config.toml")
	t.Setenv("MUSE_CONFIG", configPath)

	out := captureStdout(t, func() {
		if err := configCommand([]string{"path"}); err != nil {
			t.Fatal(err)
		}
	})
	if got, want := strings.TrimSpace(out), state.Dir(); got != want {
		t.Fatalf("config path = %q, want %q", got, want)
	}

	out = captureStdout(t, func() {
		if err := configCommand([]string{"file"}); err != nil {
			t.Fatal(err)
		}
	})
	if got := strings.TrimSpace(out); got != configPath {
		t.Fatalf("config file = %q, want %q", got, configPath)
	}

	out = captureStdout(t, func() {
		if err := configCommand([]string{"init"}); err != nil {
			t.Fatal(err)
		}
	})
	if !strings.Contains(out, "Wrote "+configPath) {
		t.Fatalf("init output = %q", out)
	}
	first, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(first), "serve_addr") {
		t.Fatalf("template = %q", first)
	}

	err = configCommand([]string{"init"})
	if err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("second init err = %v", err)
	}
	second, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(second) != string(first) {
		t.Fatal("init overwrote the existing config file")
	}
}

func TestConfigCommandRejectsUnknownSubcommand(t *testing.T) {
	err := configCommand([]string{"bogus"})
	if code, _ := classify(err); code != exitUsage {
		t.Fatalf("err = %v (code %d)", err, code)
	}
	if !strings.Contains(err.Error(), `unknown config command "bogus"`) {
		t.Fatalf("err = %v", err)
	}
}

func TestShowConfigReportsDefaultsWhenFileIsMissing(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	missing := filepath.Join(t.TempDir(), "missing.toml")
	t.Setenv("MUSE_CONFIG", missing)

	var err error
	out := captureStdout(t, func() { err = showConfig() })
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Config:    " + missing + " (not found; using defaults)",
		"State:     " + state.Dir(),
		"Format:    text",
		"Color:     auto",
		"Serve:     " + defaultServeAddr,
		"Queue wait:",
		"Timeout:",
		"Startup retry: 45s",
		"TUI theme: auto",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output is missing %q:\n%s", want, out)
		}
	}
}

func TestShowConfigReportsEveryConfiguredSetting(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	path := filepath.Join(t.TempDir(), "config.toml")
	t.Setenv("MUSE_CONFIG", path)
	toml := `
format = "json"
color = "always"
serve_addr = "127.0.0.1:9999"
serve_queue_wait = "30s"
serve_api_key_file = "/tmp/muse-key"
request_timeout = "120s"
startup_retry = "50s"
tui_theme = "dark"
browser = "firefox"
region = "DE"
proxy = "http://127.0.0.1:8080"

[agent]
max_steps = 7
command_timeout = "15s"
audit = true
allow_commands = ["git status", "ls"]
deny_commands = ["rm -rf*"]
`
	if err := os.WriteFile(path, []byte(toml), 0o600); err != nil {
		t.Fatal(err)
	}

	var err error
	out := captureStdout(t, func() { err = showConfig() })
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Config:    " + path + "\n",
		"Format:    json",
		"Color:     always",
		"Serve:     127.0.0.1:9999",
		"Queue wait: 30s",
		"Timeout:   2m0s",
		"Startup retry: 50s",
		"TUI theme: dark",
		"Browser:   firefox",
		"Region:    DE",
		"Proxy:     http://127.0.0.1:8080",
		"Key file:  /tmp/muse-key",
		"Agent:     max 7 steps, timeout 15s, audit true",
		"Allow:     git status, ls",
		"Deny:      rm -rf*",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output is missing %q:\n%s", want, out)
		}
	}
}

func TestApplyConfigFillsFlagsFromConfig(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", "")
	t.Setenv("MUSE_BROWSER", "")
	cfg := config.Config{
		StateDir:       "cfg-state",
		Browser:        "firefox",
		Region:         "DE",
		Format:         "json",
		Color:          "never",
		ServeAddr:      "127.0.0.1:9999",
		ServeQueueWait: "30s",
		RequestTimeout: "120s",
	}
	f := flags{}

	applyConfig(&f, cfg)

	if got := f.value("state-dir"); got != "cfg-state" {
		t.Errorf("state-dir = %q", got)
	}
	if got := f.value("region"); got != "DE" {
		t.Errorf("region = %q", got)
	}
	if got := os.Getenv("MUSE_BROWSER"); got != "firefox" {
		t.Errorf("MUSE_BROWSER = %q", got)
	}
	if !f.has("json") {
		t.Error("format=json did not enable --json")
	}
	if got := f.value("addr"); got != "127.0.0.1:9999" {
		t.Errorf("addr = %q", got)
	}
	if got := f.value("queue-wait"); got != "30" {
		t.Errorf("queue-wait = %q", got)
	}
	if got := f.value("timeout"); got != "120" {
		t.Errorf("timeout = %q", got)
	}
	if f.color != "never" {
		t.Errorf("color = %q", f.color)
	}
}

func TestApplyConfigKeepsFlagsAndEnvironmentOverrides(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", "env-state")
	t.Setenv("MUSE_BROWSER", "chrome")
	cfg := config.Config{
		StateDir:       "cfg-state",
		Browser:        "firefox",
		Region:         "US",
		Format:         "json",
		Color:          "always",
		ServeAddr:      "127.0.0.1:9999",
		ServeQueueWait: "30s",
		RequestTimeout: "120s",
	}
	f := flags{
		values: map[string]string{
			"state-dir":  "flag-state",
			"region":     "TR",
			"format":     "text",
			"addr":       "127.0.0.1:8888",
			"queue-wait": "5",
			"timeout":    "10",
		},
		bools: map[string]bool{},
	}

	applyConfig(&f, cfg)

	if got := f.value("state-dir"); got != "flag-state" {
		t.Errorf("state-dir = %q", got)
	}
	if got := os.Getenv("MUSE_BROWSER"); got != "chrome" {
		t.Errorf("MUSE_BROWSER = %q", got)
	}
	if got := f.value("region"); got != "TR" {
		t.Errorf("region = %q", got)
	}
	if f.has("json") {
		t.Error("--format text should override config format=json")
	}
	if got := f.value("addr"); got != "127.0.0.1:8888" {
		t.Errorf("addr = %q", got)
	}
	if got := f.value("queue-wait"); got != "5" {
		t.Errorf("queue-wait = %q", got)
	}
	if got := f.value("timeout"); got != "10" {
		t.Errorf("timeout = %q", got)
	}
	if f.color != "always" {
		t.Errorf("color = %q", f.color)
	}
}

func TestConfigOptionalCommands(t *testing.T) {
	cases := []struct {
		name string
		f    flags
		want bool
	}{
		{"help flag", flags{bools: map[string]bool{"help": true}}, true},
		{"version flag", flags{bools: map[string]bool{"version": true}}, true},
		{"no args", flags{}, false},
		{"doctor", flags{args: []string{"doctor"}}, true},
		{"config", flags{args: []string{"config"}}, true},
		{"completion", flags{args: []string{"completion"}}, true},
		{"init", flags{args: []string{"init"}}, true},
		{"help command", flags{args: []string{"help"}}, true},
		{"status", flags{args: []string{"status"}}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := configOptional(tc.f); got != tc.want {
				t.Fatalf("configOptional = %v, want %v", got, tc.want)
			}
		})
	}
}

func captureConfigOutput(t *testing.T, run func() error) (string, error) {
	t.Helper()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	original := os.Stdout
	os.Stdout = writer
	runErr := run()
	os.Stdout = original
	_ = writer.Close()
	data, _ := io.ReadAll(reader)
	return string(data), runErr
}

func TestConfigFileHonorsMUSEConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "custom.toml")
	t.Setenv(config.EnvPath, path)
	out, err := captureConfigOutput(t, func() error {
		return configCommand([]string{"file"})
	})
	if err != nil {
		t.Fatalf("config file: %v", err)
	}
	if got, want := strings.TrimSpace(out), path; got != want {
		t.Fatalf("config file = %q, want %q", got, want)
	}
}

func TestConfigInitCreatesAndRefusesOverwrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	t.Setenv(config.EnvPath, path)
	out, err := captureConfigOutput(t, func() error {
		return configCommand([]string{"init"})
	})
	if err != nil {
		t.Fatalf("config init: %v", err)
	}
	if !strings.Contains(out, path) {
		t.Fatalf("config init output = %q, want path %q", out, path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read created config: %v", err)
	}
	if string(data) != config.Template {
		t.Fatal("created config does not match template")
	}
	if err := os.WriteFile(path, []byte("# keep me\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := captureConfigOutput(t, func() error {
		return configCommand([]string{"init"})
	}); err == nil {
		t.Fatal("second config init succeeded; want error")
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != "# keep me\n" {
		t.Fatalf("config init overwrote existing file: %q", after)
	}
}

func TestConfigShowPrintsValues(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	content := "format = \"json\"\ncolor = \"never\"\nregion = \"eu\"\nbrowser = \"firefox\"\ntui_history = false\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	stateDir := t.TempDir()
	t.Setenv(config.EnvPath, path)
	t.Setenv("MUSE_STATE_DIR", stateDir)
	out, err := captureConfigOutput(t, showConfig)
	if err != nil {
		t.Fatalf("show config: %v", err)
	}
	for _, want := range []string{path, stateDir, "json", "never", "eu", "firefox", "TUI history: false"} {
		if !strings.Contains(out, want) {
			t.Errorf("config show output missing %q:\n%s", want, out)
		}
	}
}

func TestConfigUnknownSubcommandErrors(t *testing.T) {
	err := configCommand([]string{"bogus"})
	if err == nil {
		t.Fatal("unknown config subcommand succeeded; want error")
	}
	if !strings.Contains(err.Error(), "unknown config command") {
		t.Fatalf("error = %q, want unknown config command", err)
	}
}
