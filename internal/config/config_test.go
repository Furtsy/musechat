package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func writeTemp(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), FileName)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadMissingFileIsEmpty(t *testing.T) {
	cfg, err := LoadFrom(filepath.Join(t.TempDir(), "absent.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cfg, Config{}) {
		t.Fatalf("missing file = %+v, want zero config", cfg)
	}
}

func TestLoadValid(t *testing.T) {
	path := writeTemp(t, `
state_dir = "~/state"
browser = "C:/Chrome/chrome.exe"
region = "EU"
format = "json"
color = "never"
serve_addr = "127.0.0.1:9999"
serve_queue_wait = "45s"
serve_emulate_tools = true
`)
	cfg, err := LoadFrom(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.StateDir != "~/state" || cfg.Browser != "C:/Chrome/chrome.exe" || cfg.Region != "EU" {
		t.Fatalf("unexpected config: %+v", cfg)
	}
	if cfg.Format != "json" || cfg.Color != "never" || cfg.ServeAddr != "127.0.0.1:9999" {
		t.Fatalf("unexpected config: %+v", cfg)
	}
	if got := cfg.QueueWait(); got != 45*time.Second {
		t.Fatalf("QueueWait = %v, want 45s", got)
	}
	if !cfg.ServeEmulateTools {
		t.Fatal("ServeEmulateTools = false, want true")
	}
}

func TestServeEmulateToolsDefaultsFalse(t *testing.T) {
	cfg, err := LoadFrom(writeTemp(t, "# nothing\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ServeEmulateTools {
		t.Fatal("ServeEmulateTools default must be false")
	}
}

func TestLoadExtended(t *testing.T) {
	path := writeTemp(t, `
serve_api_key_file = "~/key"
request_timeout = "2m"
startup_retry = "30s"
proxy = "http://127.0.0.1:8080"
tui_theme = "dark"

[agent]
max_steps = 40
command_timeout = "5m"
auto_edits = true
allow_safe_commands = true
audit = false
allow_commands = ["go test*", "git status"]
deny_commands = ["git push*"]
`)
	cfg, err := LoadFrom(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ServeAPIKeyFile != "~/key" || cfg.TUITheme != "dark" {
		t.Fatalf("unexpected config: %+v", cfg)
	}
	if got := cfg.RequestTimeoutDuration(); got != 2*time.Minute {
		t.Fatalf("RequestTimeout = %v", got)
	}
	if got := cfg.StartupRetryDuration(); got != 30*time.Second {
		t.Fatalf("StartupRetry = %v", got)
	}
	if got := cfg.CommandTimeoutDuration(); got != 5*time.Minute {
		t.Fatalf("CommandTimeout = %v", got)
	}
	agent := cfg.Agent
	if agent.MaxSteps != 40 || !agent.AutoEdits || !agent.AllowSafeCommands || agent.Audit {
		t.Fatalf("unexpected agent config: %+v", agent)
	}
	if len(agent.AllowCommands) != 2 || len(agent.DenyCommands) != 1 {
		t.Fatalf("unexpected agent patterns: %+v", agent)
	}
}

func TestTUIHistoryConfig(t *testing.T) {
	cfg, err := LoadFrom(writeTemp(t, "tui_history = false\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.TUIHistoryEnabled() {
		t.Fatal("tui_history = false did not disable history")
	}
	if cfg.TUIHistory == nil || *cfg.TUIHistory {
		t.Fatalf("tui_history parsed as %#v", cfg.TUIHistory)
	}
	cfg, err = LoadFrom(writeTemp(t, "tui_history = true\n"))
	if err != nil || !cfg.TUIHistoryEnabled() {
		t.Fatalf("tui_history = true: %+v err=%v", cfg, err)
	}
	cfg, err = LoadFrom(writeTemp(t, "# default\n"))
	if err != nil || !cfg.TUIHistoryEnabled() {
		t.Fatalf("absent tui_history must default on: %+v err=%v", cfg, err)
	}
	if _, err := LoadFrom(writeTemp(t, "tui_history = \"no\"\n")); err == nil {
		t.Fatal("non-boolean tui_history was accepted")
	}
}

func TestLoadEmptyFile(t *testing.T) {
	cfg, err := LoadFrom(writeTemp(t, "# nothing yet\n"))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cfg, Config{}) {
		t.Fatalf("empty file = %+v", cfg)
	}
}

func TestLoadRejectsBadValues(t *testing.T) {
	cases := map[string]string{
		"format":        `format = "yaml"`,
		"color":         `color = "sometimes"`,
		"serve_addr":    `serve_addr = "127.0.0.1"`,
		"queue wait":    `serve_queue_wait = "soon"`,
		"queue range":   `serve_queue_wait = "0s"`,
		"unknown":       `formatt = "json"`,
		"syntax":        `format = `,
		"request":       `request_timeout = "soon"`,
		"request range": `request_timeout = "2h"`,
		"retry":         `startup_retry = "1s"`,
		"proxy":         `proxy = "socks5://127.0.0.1:1080"`,
		"theme":         `tui_theme = "neon"`,
		"max steps":     `[agent]` + "\n" + `max_steps = 201`,
		"cmd timeout":   `[agent]` + "\n" + `command_timeout = "0s"`,
		"empty pattern": `[agent]` + "\n" + `allow_commands = ["  "]`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := LoadFrom(writeTemp(t, body)); err == nil {
				t.Fatalf("%q should be rejected", body)
			}
		})
	}
}

func TestPathHonoursEnv(t *testing.T) {
	want := filepath.Join(t.TempDir(), "custom.toml")
	t.Setenv(EnvPath, want)
	got, err := Path()
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("Path = %q, want %q", got, want)
	}
}

func TestWriteDefault(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", FileName)
	if err := WriteDefault(path); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != Template {
		t.Fatal("written file does not match the template")
	}
	cfg, err := LoadFrom(path)
	if err != nil {
		t.Fatalf("the template must parse: %v", err)
	}
	if cfg.Format != "text" || cfg.Color != "auto" || cfg.ServeAddr != "127.0.0.1:11435" {
		t.Fatalf("template defaults = %+v", cfg)
	}
	if cfg.ServeEmulateTools {
		t.Fatal("template serve_emulate_tools default must be false")
	}
	if cfg.RequestTimeoutDuration() != 90*time.Second || cfg.StartupRetryDuration() != 45*time.Second {
		t.Fatalf("template timeouts = %+v", cfg)
	}
	if cfg.Agent.MaxSteps != 25 || !cfg.Agent.Audit || len(cfg.Agent.AllowCommands) == 0 {
		t.Fatalf("template agent = %+v", cfg.Agent)
	}
	if !cfg.TUIHistoryEnabled() {
		t.Fatal("template tui_history default must be enabled")
	}
	if !strings.Contains(Template, "tui_history") || !strings.Contains(Template, "MUSECHAT_NO_HISTORY") {
		t.Fatal("template does not document tui_history/MUSECHAT_NO_HISTORY")
	}
	if err := WriteDefault(path); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("second WriteDefault = %v, want already exists", err)
	}
}

func TestRedactProxy(t *testing.T) {
	if got := RedactProxy("http://user:secret@127.0.0.1:8080"); strings.Contains(got, "secret") || !strings.Contains(got, "127.0.0.1:8080") {
		t.Fatalf("RedactProxy leaked credentials: %q", got)
	}
	if got := RedactProxy("http://127.0.0.1:8080"); got != "http://127.0.0.1:8080" {
		t.Fatalf("RedactProxy changed a credential-free URL: %q", got)
	}
}

func TestRedactProxyHidesMalformedURLs(t *testing.T) {
	for _, raw := range []string{"http://user:hunter2%zz@host:8080", "user:hunter2@host:8080", "http:user:hunter2@host", "http://us#er:hunter2@host", "http://user:p@x/hunter2@host"} {
		if got := RedactProxy(raw); strings.Contains(got, "hunter2") {
			t.Errorf("RedactProxy(%q) = %q", raw, got)
		}
	}
	if got := RedactProxy(""); got != "" {
		t.Errorf("RedactProxy(\"\") = %q", got)
	}
}
