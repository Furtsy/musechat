// Package cli implements the `musechat` command-line interface.
package cli

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Furtsy/musechat/internal/agent"
	"github.com/Furtsy/musechat/internal/config"
	"github.com/Furtsy/musechat/internal/openaiserver"
	"github.com/Furtsy/musechat/internal/state"
	"github.com/Furtsy/musechat/internal/tui"
)

// Version is the CLI version. Release builds may override it with -ldflags.
var Version = stampVersion

// Run executes the CLI and returns a process exit code.
func Run(argv []string) int {
	code, err := run(argv)
	if err != nil {
		reportError(err, argv)
	}
	return code
}

func run(argv []string) (int, error) {
	tui.EnableConsole()
	f, err := parseArgs(argv)
	if err != nil {
		return exitCode(err)
	}
	cfg, err := config.Load()
	if err != nil {
		if !configOptional(f) {
			return exitCode(err)
		}
		// doctor and the config file/path/init commands must still run so
		// they can report or repair the broken file.
		cfg = config.Config{}
	}
	applyConfig(&f, cfg)
	f.cfg = cfg
	if dir := f.value("state-dir"); dir != "" {
		if err := setStateDir(dir); err != nil {
			return exitCode(err)
		}
	}
	p := makePainter(isTTY(os.Stdout) && !f.has("json") && useColor(f))
	log := makeLogger(f, p)
	if f.has("version") {
		_, _ = fmt.Fprintln(os.Stdout, resolvedVersion())
		return 0, nil
	}
	if f.has("help") {
		return exitCode(helpCommand(f.args, p))
	}
	if len(f.args) == 0 {
		st, err := state.Load()
		if err != nil {
			return exitCode(err)
		}
		return exitCode(defaultCommand(&st, f, p, log))
	}
	return runCommand(f.args[0], f.args[1:], f, p, log)
}

// env carries everything a command needs. st is nil for commands that do not
// load the state file.
type env struct {
	st   *state.State
	f    flags
	rest []string
	p    painter
	log  func(string, string)
}

type command struct {
	run        func(e env) (int, error)
	needsState bool
}

func withState(fn func(e env) error) command {
	return command{needsState: true, run: func(e env) (int, error) { return exitCode(fn(e)) }}
}

func withoutState(fn func(e env) error) command {
	return command{run: func(e env) (int, error) { return exitCode(fn(e)) }}
}

// commandTable is the single list of top-level commands: it drives dispatch
// and shell completion. A function, not a variable, so handlers may use it.
func commandTable() map[string]command {
	status := command{needsState: true, run: func(e env) (int, error) { return statusCommand(e.st, e.f, e.p) }}
	chatCmd := withState(func(e env) error { return chatCommand(e.st, e.f, e.rest, e.p, e.log) })
	account := withState(func(e env) error { return accountCommand(e.st, e.f, e.rest, e.p, e.log) })
	agentEntry := withState(func(e env) error { return agentCommand(e.st, e.f, e.rest, e.p, e.log) })
	return map[string]command{
		"login":            withState(func(e env) error { return loginCommand(e.st, e.f, e.rest, e.p, e.log) }),
		"account":          account,
		"accounts":         account,
		"status":           status,
		"whoami":           status,
		"chat":             chatCmd,
		"ask":              chatCmd,
		"history":          withState(func(e env) error { return historyCommand(e.st, e.f, e.p, e.log) }),
		"chats":            withState(func(e env) error { return chatsCommand(e.st, e.f, e.p, e.log) }),
		"__complete-chats": withoutState(func(e env) error { return completeChatsCommand() }),
		"new":              withState(func(e env) error { return newCommand(e.st, e.f, e.p) }),
		"open":             withState(func(e env) error { return openCommand(e.st, e.f, e.rest, e.p, e.log) }),
		"rename":           withState(func(e env) error { return renameCommand(e.st, e.f, e.rest, e.p, e.log) }),
		"pin":              withState(func(e env) error { return pinCommand(e.st, e.f, e.rest, e.p, e.log) }),
		"unpin":            withState(func(e env) error { return unpinCommand(e.st, e.f, e.rest, e.p, e.log) }),
		"archive":          withState(func(e env) error { return archiveCommand(e.st, e.f, e.rest, e.p, e.log) }),
		"unarchive":        withState(func(e env) error { return unarchiveCommand(e.st, e.f, e.rest, e.p, e.log) }),
		"delete":           withState(func(e env) error { return deleteCommand(e.st, e.f, e.rest, e.p, e.log) }),
		"serve":            withState(func(e env) error { return serveCommand(e.st, e.f, e.log) }),
		"mcp":              withState(func(e env) error { return mcpCommand(e.st, e.f, e.log) }),
		"raw":              withState(func(e env) error { return rawCommand(e.st, e.f, e.rest, e.log) }),
		"agent":            agentEntry,
		"code":             agentEntry,
		"logout":           withoutState(func(e env) error { return logoutCommand(e.f, e.p) }),
		"config":           withoutState(func(e env) error { return configCommandWith(e.rest, e.f) }),
		"completion":       withoutState(func(e env) error { return printShellScript(e.rest, completionScript) }),
		"skill":            withoutState(func(e env) error { return skillCommand(e.rest, e.f) }),
		"export":           withState(func(e env) error { return exportCommand(e.st, e.f, e.log) }),
		"search":           withoutState(func(e env) error { return searchCommandWithLog(e.f, e.rest, e.p, e.log) }),
		"init":             withoutState(func(e env) error { return printShellScript(e.rest, initScript) }),
		"fix":              withState(func(e env) error { return fixCommand(e.st, e.f, e.log) }),
		"commit":           withState(func(e env) error { return commitCommand(e.st, e.f, e.log) }),
		"demo":             withoutState(func(e env) error { return demoCommand(e.f) }),
		"doctor":           {run: func(e env) (int, error) { return doctorCommand(e.f) }},
		"help":             withoutState(func(e env) error { return helpCommand(e.rest, e.p) }),
	}
}

func runCommand(name string, rest []string, f flags, p painter, log func(string, string)) (int, error) {
	cmd, ok := commandTable()[name]
	if !ok {
		if guess := suggestCommand(name); guess != "" {
			return exitUsage, usagef("unknown command %q. Did you mean `musechat %s`? Run `musechat --help` for the full list.", name, guess)
		}
		return exitUsage, usagef("unknown command %q. Run `musechat --help`.", name)
	}
	e := env{f: f, rest: rest, p: p, log: log}
	if cmd.needsState {
		st, err := state.Load()
		if err != nil {
			return exitCode(err)
		}
		e.st = &st
	}
	return cmd.run(e)
}

// applyConfig folds config-file values into the parsed flags. Explicit
// command-line flags always win; environment variables win where a command
// reads them directly.
func applyConfig(f *flags, cfg config.Config) {
	if f.values == nil {
		f.values = map[string]string{}
	}
	if f.bools == nil {
		f.bools = map[string]bool{}
	}
	if f.value("state-dir") == "" && os.Getenv("MUSE_STATE_DIR") == "" && cfg.StateDir != "" {
		f.values["state-dir"] = cfg.StateDir
	}
	if f.value("region") == "" && cfg.Region != "" {
		f.values["region"] = cfg.Region
	}
	if os.Getenv("MUSE_BROWSER") == "" && cfg.Browser != "" {
		_ = os.Setenv("MUSE_BROWSER", cfg.Browser)
	}
	if cfg.Format == "json" && !f.has("json") && f.value("format") == "" {
		f.bools["json"] = true
	}
	if f.value("addr") == "" && cfg.ServeAddr != "" {
		f.values["addr"] = cfg.ServeAddr
	}
	if wait := cfg.QueueWait(); wait > 0 && f.value("queue-wait") == "" {
		f.values["queue-wait"] = strconv.FormatFloat(wait.Seconds(), 'f', -1, 64)
	}
	if timeout := cfg.RequestTimeoutDuration(); timeout > 0 && f.value("timeout") == "" {
		f.values["timeout"] = strconv.FormatFloat(timeout.Seconds(), 'f', -1, 64)
	}
	f.color = cfg.Color
}

// configOptional reports whether a command can run with a broken config file.
func configOptional(f flags) bool {
	if f.has("help") || f.has("version") {
		return true
	}
	if len(f.args) == 0 {
		return false
	}
	switch f.args[0] {
	case "doctor", "config", "completion", "init", "help":
		return true
	}
	return false
}

func configCommandWith(rest []string, f flags) error {
	command := "show"
	if len(rest) > 0 {
		command = rest[0]
	}
	switch command {
	case "path":
		dir := state.Dir()
		if dir == "" {
			return usagef("cannot determine the state directory; set --state-dir or MUSE_STATE_DIR")
		}
		_, _ = fmt.Fprintln(os.Stdout, dir)
		return nil
	case "file":
		path, err := config.Path()
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintln(os.Stdout, path)
		return nil
	case "init":
		path, err := config.Path()
		if err != nil {
			return err
		}
		if err := config.WriteDefault(path); err != nil {
			return err
		}
		_, _ = fmt.Fprintf(os.Stdout, "Wrote %s\n", path)
		return nil
	case "show":
		return showConfigWith(f)
	default:
		return usagef("unknown config command %q", rest[0])
	}
}

// configAgentView is the [agent] table of the effective configuration.
type configAgentView struct {
	MaxSteps          int      `json:"max_steps"`
	CommandTimeout    string   `json:"command_timeout"`
	AutoEdits         bool     `json:"auto_edits"`
	AllowSafeCommands bool     `json:"allow_safe_commands"`
	Audit             bool     `json:"audit"`
	AllowCommands     []string `json:"allow_commands,omitempty"`
	DenyCommands      []string `json:"deny_commands,omitempty"`
}

// configView is the effective configuration shown by `config show`. The same
// values feed the human output and the --json output.
type configView struct {
	Path            string           `json:"path"`
	Exists          bool             `json:"exists"`
	StateDir        string           `json:"state_dir"`
	Format          string           `json:"format"`
	Color           string           `json:"color"`
	ServeAddr       string           `json:"serve_addr"`
	ServeQueueWait  string           `json:"serve_queue_wait"`
	EmulateTools    bool             `json:"serve_emulate_tools"`
	RequestTimeout  string           `json:"request_timeout"`
	StartupRetry    string           `json:"startup_retry"`
	TUITheme        string           `json:"tui_theme"`
	TUIHistory      bool             `json:"tui_history"`
	Browser         string           `json:"browser,omitempty"`
	Region          string           `json:"region,omitempty"`
	Proxy           string           `json:"proxy,omitempty"`
	ServeAPIKeyFile string           `json:"serve_api_key_file,omitempty"`
	Agent           *configAgentView `json:"agent,omitempty"`
}

// showConfigWith prints the effective settings: the file's values, or the built-in
// default for every key it leaves out.
func showConfigWith(f flags) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	view, where := effectiveConfig(cfg)
	if f.has("json") {
		printJSON(view)
		return nil
	}
	_, _ = fmt.Fprintf(os.Stdout, "Config:    %s\nState:     %s\nFormat:    %s\nColor:     %s\nServe:     %s\nQueue wait: %s\nTimeout:   %s\nStartup retry: %s\nTUI theme: %s\n",
		where, view.StateDir, view.Format, view.Color, view.ServeAddr, view.ServeQueueWait, view.RequestTimeout, view.StartupRetry, view.TUITheme)
	_, _ = fmt.Fprintf(os.Stdout, "Emulate tools: %t\n", view.EmulateTools)
	_, _ = fmt.Fprintf(os.Stdout, "TUI history: %t\n", view.TUIHistory)
	if view.Browser != "" {
		_, _ = fmt.Fprintf(os.Stdout, "Browser:   %s\n", view.Browser)
	}
	if view.Region != "" {
		_, _ = fmt.Fprintf(os.Stdout, "Region:    %s\n", view.Region)
	}
	if view.Proxy != "" {
		_, _ = fmt.Fprintf(os.Stdout, "Proxy:     %s\n", view.Proxy)
	}
	if view.ServeAPIKeyFile != "" {
		_, _ = fmt.Fprintf(os.Stdout, "Key file:  %s\n", view.ServeAPIKeyFile)
	}
	if agentView := view.Agent; agentView != nil {
		_, _ = fmt.Fprintf(os.Stdout, "Agent:     max %d steps, timeout %s, audit %t, auto-edits %t, safe commands %t\n",
			agentView.MaxSteps, agentView.CommandTimeout, agentView.Audit, agentView.AutoEdits, agentView.AllowSafeCommands)
		if len(agentView.AllowCommands) > 0 {
			_, _ = fmt.Fprintf(os.Stdout, "Allow:     %s\n", strings.Join(agentView.AllowCommands, ", "))
		}
		if len(agentView.DenyCommands) > 0 {
			_, _ = fmt.Fprintf(os.Stdout, "Deny:      %s\n", strings.Join(agentView.DenyCommands, ", "))
		}
	}
	return nil
}

// effectiveConfig resolves the configured values with their built-in defaults.
func effectiveConfig(cfg config.Config) (configView, string) {
	path, pathErr := config.Path()
	where := path
	exists := false
	if pathErr != nil {
		where = "(unknown: " + pathErr.Error() + ")"
	} else if _, statErr := os.Stat(path); os.IsNotExist(statErr) {
		where += " (not found; using defaults)"
	} else if statErr == nil {
		exists = true
	}
	format, color, addr := "text", "auto", defaultServeAddr
	if cfg.Format != "" {
		format = cfg.Format
	}
	if cfg.Color != "" {
		color = cfg.Color
	}
	if cfg.ServeAddr != "" {
		addr = cfg.ServeAddr
	}
	wait := cfg.QueueWait()
	if wait <= 0 {
		wait = openaiserver.DefaultQueueWait
	}
	requestTimeout, startupRetry, theme := defaultReplyTimeout, 45*time.Second, "auto"
	if value := cfg.RequestTimeoutDuration(); value > 0 {
		requestTimeout = value
	}
	if value := cfg.StartupRetryDuration(); value > 0 {
		startupRetry = value
	}
	if cfg.TUITheme != "" {
		theme = cfg.TUITheme
	}
	view := configView{
		Path:            path,
		Exists:          exists,
		StateDir:        state.Dir(),
		Format:          format,
		Color:           color,
		ServeAddr:       addr,
		ServeQueueWait:  wait.String(),
		EmulateTools:    cfg.ServeEmulateTools,
		RequestTimeout:  requestTimeout.String(),
		StartupRetry:    startupRetry.String(),
		TUITheme:        theme,
		TUIHistory:      cfg.TUIHistoryEnabled(),
		Browser:         cfg.Browser,
		Region:          cfg.Region,
		Proxy:           config.RedactProxy(cfg.Proxy),
		ServeAPIKeyFile: cfg.ServeAPIKeyFile,
	}
	if hasAgentConfig(cfg.Agent) {
		agentView := &configAgentView{
			MaxSteps:          agent.DefaultMaxSteps,
			CommandTimeout:    agent.DefaultCommandTimeout.String(),
			AutoEdits:         cfg.Agent.AutoEdits,
			AllowSafeCommands: cfg.Agent.AllowSafeCommands,
			Audit:             cfg.Agent.Audit,
			AllowCommands:     cfg.Agent.AllowCommands,
			DenyCommands:      cfg.Agent.DenyCommands,
		}
		if cfg.Agent.MaxSteps > 0 {
			agentView.MaxSteps = cfg.Agent.MaxSteps
		}
		if value := cfg.CommandTimeoutDuration(); value > 0 {
			agentView.CommandTimeout = value.String()
		}
		view.Agent = agentView
	}
	return view, where
}

// hasAgentConfig reports whether config.toml sets any [agent] key.
func hasAgentConfig(a config.AgentConfig) bool {
	return a.MaxSteps > 0 || a.CommandTimeout != "" || a.AutoEdits || a.AllowSafeCommands || a.Audit ||
		len(a.AllowCommands) > 0 || len(a.DenyCommands) > 0
}

func exitCode(err error) (int, error) {
	code, _ := classify(err)
	return code, err
}

func setStateDir(dir string) error {
	expanded := state.ExpandHomeFromEnv(dir)
	if expanded == "" {
		return usagef("cannot resolve --state-dir %q: the home directory is unknown; use an absolute path", dir)
	}
	if err := os.Setenv("MUSE_STATE_DIR", expanded); err != nil {
		return fmt.Errorf("cannot set state directory: %w", err)
	}
	return nil
}
