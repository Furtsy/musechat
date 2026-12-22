// Package config loads the optional ~/.muse-cli/config.toml. Every key is
// optional: an absent file means every command keeps its built-in default.
package config

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/Furtsy/musechat/internal/httpx"
)

const (
	// DirName is the legacy per-user directory that also holds the config.
	DirName = ".muse-cli"
	// FileName is the config file inside DirName.
	FileName = "config.toml"
	// EnvPath overrides the config path (used by tests and unusual installs).
	EnvPath = "MUSE_CONFIG"

	minQueueWait = time.Second
	maxQueueWait = 10 * time.Minute

	minRequestTimeout = time.Second
	maxRequestTimeout = time.Hour
	minStartupRetry   = 5 * time.Second
	maxStartupRetry   = 5 * time.Minute
	maxAgentSteps     = 200
)

// Config mirrors config.toml. Empty strings mean "use the built-in default".
type Config struct {
	StateDir          string      `toml:"state_dir"`
	Browser           string      `toml:"browser"`
	Region            string      `toml:"region"`
	Format            string      `toml:"format"`
	Color             string      `toml:"color"`
	ServeAddr         string      `toml:"serve_addr"`
	ServeQueueWait    string      `toml:"serve_queue_wait"`
	ServeAPIKeyFile   string      `toml:"serve_api_key_file"`
	ServeEmulateTools bool        `toml:"serve_emulate_tools"`
	RequestTimeout    string      `toml:"request_timeout"`
	StartupRetry      string      `toml:"startup_retry"`
	Proxy             string      `toml:"proxy"`
	TUITheme          string      `toml:"tui_theme"`
	TUIHistory        *bool       `toml:"tui_history"`
	Agent             AgentConfig `toml:"agent"`
}

// TUIHistoryEnabled reports whether the TUI/line REPL persists input history.
// History is on by default; tui_history = false or MUSECHAT_NO_HISTORY=1
// disables it (the environment is checked by internal/tui).
func (c Config) TUIHistoryEnabled() bool {
	return c.TUIHistory == nil || *c.TUIHistory
}

// AgentConfig holds the defaults of `musechat agent`. Command-line flags win.
type AgentConfig struct {
	AllowCommands     []string `toml:"allow_commands"`
	DenyCommands      []string `toml:"deny_commands"`
	MaxSteps          int      `toml:"max_steps"`
	CommandTimeout    string   `toml:"command_timeout"`
	AutoEdits         bool     `toml:"auto_edits"`
	AllowSafeCommands bool     `toml:"allow_safe_commands"`
	Audit             bool     `toml:"audit"`
}

// Path returns the config file path: MUSE_CONFIG when set, otherwise
// ~/.muse-cli/config.toml.
func Path() (string, error) {
	if value := strings.TrimSpace(os.Getenv(EnvPath)); value != "" {
		return value, nil
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", errors.New("cannot determine the home directory; set MUSE_CONFIG to a config file path")
	}
	return filepath.Join(home, DirName, FileName), nil
}

// Load reads the default config file. A missing file is not an error.
func Load() (Config, error) {
	path, err := Path()
	if err != nil {
		return Config{}, err
	}
	return LoadFrom(path)
}

// LoadFrom reads one config file. A missing file is not an error.
func LoadFrom(path string) (Config, error) {
	var cfg Config
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return cfg, fmt.Errorf("cannot read %s: %w", path, err)
	}
	meta, err := toml.Decode(string(data), &cfg)
	if err != nil {
		return Config{}, fmt.Errorf("invalid %s: %w", path, err)
	}
	if keys := meta.Undecoded(); len(keys) > 0 {
		names := make([]string, len(keys))
		for i, key := range keys {
			names[i] = key.String()
		}
		return Config{}, fmt.Errorf("invalid %s: unknown key(s): %s", path, strings.Join(names, ", "))
	}
	if err := cfg.validate(); err != nil {
		return Config{}, fmt.Errorf("invalid %s: %w", path, err)
	}
	return cfg, nil
}

func (c Config) validate() error {
	switch c.Format {
	case "", "text", "json":
	default:
		return fmt.Errorf("format must be \"text\" or \"json\", not %q", c.Format)
	}
	switch c.Color {
	case "", "auto", "always", "never":
	default:
		return fmt.Errorf("color must be \"auto\", \"always\" or \"never\", not %q", c.Color)
	}
	if c.ServeAddr != "" {
		if _, _, err := net.SplitHostPort(c.ServeAddr); err != nil {
			return fmt.Errorf("serve_addr must be host:port, not %q", c.ServeAddr)
		}
	}
	if c.ServeQueueWait != "" {
		wait, err := time.ParseDuration(c.ServeQueueWait)
		if err != nil {
			return fmt.Errorf("serve_queue_wait must be a duration such as \"20s\", not %q", c.ServeQueueWait)
		}
		if wait < minQueueWait || wait > maxQueueWait {
			return fmt.Errorf("serve_queue_wait must be between %s and %s", minQueueWait, maxQueueWait)
		}
	}
	if err := checkDuration("request_timeout", c.RequestTimeout, minRequestTimeout, maxRequestTimeout); err != nil {
		return err
	}
	if err := checkDuration("startup_retry", c.StartupRetry, minStartupRetry, maxStartupRetry); err != nil {
		return err
	}
	if c.Proxy != "" {
		parsed, err := url.Parse(c.Proxy)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			return fmt.Errorf("proxy must be an http:// or https:// URL, not %q", RedactProxy(c.Proxy))
		}
	}
	switch c.TUITheme {
	case "", "auto", "light", "dark":
	default:
		return fmt.Errorf("tui_theme must be \"auto\", \"light\" or \"dark\", not %q", c.TUITheme)
	}
	if c.Agent.MaxSteps < 0 || c.Agent.MaxSteps > maxAgentSteps {
		return fmt.Errorf("agent.max_steps must be between 1 and %d", maxAgentSteps)
	}
	if err := checkDuration("agent.command_timeout", c.Agent.CommandTimeout, minRequestTimeout, maxRequestTimeout); err != nil {
		return err
	}
	for _, pattern := range append(append([]string{}, c.Agent.AllowCommands...), c.Agent.DenyCommands...) {
		if strings.TrimSpace(pattern) == "" {
			return errors.New("agent command patterns must not be empty")
		}
	}
	return nil
}

func checkDuration(name, value string, low, high time.Duration) error {
	if value == "" {
		return nil
	}
	parsed, err := time.ParseDuration(value)
	if err != nil {
		return fmt.Errorf("%s must be a duration such as \"30s\", not %q", name, value)
	}
	if parsed < low || parsed > high {
		return fmt.Errorf("%s must be between %s and %s", name, low, high)
	}
	return nil
}

// QueueWait returns the parsed serve_queue_wait, or zero for "unset".
func (c Config) QueueWait() time.Duration {
	wait, err := time.ParseDuration(c.ServeQueueWait)
	if err != nil {
		return 0
	}
	return wait
}

// RequestTimeoutDuration returns the parsed request_timeout, or zero.
func (c Config) RequestTimeoutDuration() time.Duration {
	value, _ := time.ParseDuration(c.RequestTimeout)
	return value
}

// StartupRetryDuration returns the parsed startup_retry, or zero.
func (c Config) StartupRetryDuration() time.Duration {
	value, _ := time.ParseDuration(c.StartupRetry)
	return value
}

// CommandTimeoutDuration returns the parsed agent.command_timeout, or zero.
func (c Config) CommandTimeoutDuration() time.Duration {
	value, _ := time.ParseDuration(c.Agent.CommandTimeout)
	return value
}

// Template is the commented file written by `musechat config init`.
const Template = `# ~/.muse-cli/config.toml - optional settings for musechat.
# Every key is optional and command-line flags always win.

# Where the session and saved accounts live (empty = OS default state directory).
# state_dir = ""

# Browser used by "musechat login --browser" (a name or an executable path).
# browser = ""

# Region for the sign-in flow.
# region = "US"

# Default output format: "text" or "json".
format = "text"

# Color: "auto" (only on a terminal), "always" or "never".
color = "auto"

# Local OpenAI/Anthropic-compatible API ("musechat serve").
serve_addr = "127.0.0.1:11435"
# How long a request may wait while Muse is busy, e.g. "20s".
serve_queue_wait = "20s"
# Read the API key from this file instead of --api-key. MUSE_API_KEY also works.
# serve_api_key_file = "~/.config/musechat/api-key"
# Emulate tool calling in plain text instead of rejecting client tools.
serve_emulate_tools = false

# Longest a single Muse reply may take.
request_timeout = "90s"
# How long to retry while a Muse VM reports startup_not_ready.
startup_retry = "45s"
# Optional HTTP proxy for Muse requests, e.g. "http://127.0.0.1:8080".
# proxy = ""

# TUI colours: "auto", "light" or "dark".
tui_theme = "auto"

# Persist REPL/input history under the state directory (true/false).
# MUSECHAT_NO_HISTORY=1 also disables it for one process.
tui_history = true

# Defaults for "musechat agent". Flags still win.
[agent]
max_steps = 25
command_timeout = "120s"
auto_edits = false
allow_safe_commands = false
# Append commands (not their output) to <state>/agent-audit.jsonl.
audit = true
# Exact command or a prefix ending in "*", checked before asking. Deny wins.
# A prefix allow pattern never matches a command with shell metacharacters
# (; & | $ ( ) < > { } backtick, newline) or --output, and covers whole words only:
# "git diff*" does not allow "git difftool". deny_commands is a best-effort
# convenience, NOT a security boundary: a shell can reach the same effect in
# many ways. Keep the approval prompt on for anything that matters.
allow_commands = ["git status", "git diff"]
deny_commands = ["rm -rf*", "git push*"]
`

// RedactProxy hides proxy credentials before displaying or logging a URL.
func RedactProxy(raw string) string {
	return httpx.RedactProxy(raw)
}

// WriteDefault creates the config file with Template. It never overwrites.
func WriteDefault(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("cannot create %s: %w", filepath.Dir(path), err)
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf("%s already exists; edit it instead", path)
		}
		return fmt.Errorf("cannot create %s: %w", path, err)
	}
	if _, err := file.WriteString(Template); err != nil {
		_ = file.Close()
		return fmt.Errorf("cannot write %s: %w", path, err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("cannot write %s: %w", path, err)
	}
	return nil
}
