package cli

import (
	"fmt"
	"os"
	"strings"
)

func helpText(p painter) string {
	h := func(text string) string { return p.paint("bold", text) }
	return fmt.Sprintf(`%s %s - unofficial CLI for Muse

%s
  musechat <command> [options]

%s
  login                 Sign in (use --browser for automatic cookie capture)
  status, whoami        Show account, VM and current chat
  chat [prompt...]      Send one prompt, or start an interactive chat
                        With prompt arguments stdin is never read; add --stdin (or a `+"`-`"+` argument)
                        to send piped input first as context: git diff | musechat ask --stdin "commit message"
  ask [prompt...]       Alias for chat
  history               Print the current chat history
  chats                 List your chats
  new                   Start a new chat
  open <number|id>      Switch to a chat from `+"`musechat chats`"+`
  rename <chat> <title> Rename a chat (number, id or unique id prefix)
  pin <chat>            Pin a chat
  unpin <chat>          Unpin a chat
  archive <chat>        Archive a chat
  unarchive <chat>      Unarchive a chat
  delete <chat>         Delete a chat (asks first; use --yes in scripts)
  account, accounts     List saved accounts
  account add           Sign in and save another account
  account switch <n>    Switch the active account
  account remove <n>    Remove a saved account (alias: delete)
  account current       Show the active account
  serve                 Run a local OpenAI and Anthropic style API (127.0.0.1:11435)
  mcp                   Run an MCP server on stdio, or over loopback HTTP with --http
                        (tools: muse_ask, muse_chats, muse_history, muse_search, muse_export)
  raw <method>          Call any known Muse gateway method directly (raw --list for methods)
  agent <task...>       EXPERIMENTAL coding agent: file tools stay in this folder, approved commands do not (alias: code)
                        Asks before every write and command; see "Agent options"
  logout                End the local session (accounts stay saved)
  demo                  Try the full-screen chat UI on sample data (nothing is sent)
  config show           Show effective settings from ~/.muse-cli/config.toml (--json)
  config init           Create a commented config.toml (never overwrites)
  config file           Print the config file path
  config path           Print the state directory
  doctor [--online]     Check setup; --online also tests the Muse session
                        (version, state dir, session, browsers, network)
  completion <shell>    Print a completion script: bash, zsh, fish, powershell
  skill [print|install|path]
                        Print or install the bundled agent skill (--dir <skills-dir>)
                        Default install: ~/.agents/skills/musechat/SKILL.md
  export                Save chats as Markdown, JSON or HTML (--format, --out, --session <id>|--all)
                        With no --session/--all flag it exports all chats (same as --all)
  search <query>        Search exported chats recursively: words, "phrases", -excluded (--dir, --limit)
  search --remote <q>   Search your remote chats on Muse (--limit, --session|--chat <id>)
  init <shell>          Print shell integration: `+"`mf`"+` (explain and fix the last failed command)
  fix --cmd <text>      Ask Muse to explain a failed command (--cmd-env VAR, --exit N, --output-file F)
  commit [--apply]      Draft a Conventional Commits message from the staged diff (--all)
  help [command]        Show this help, or the options of one command

%s
  --email <address>     Send the code to an email address
  --phone <number>      Send the code to a phone number (E.164 recommended)
  --region <CC>         Region for the auth flow (default US)
  --label <name>        Label for a saved account
  --browser             Skip the menu and capture the browser session
  --cookie <value>      Import a hatch_sess cookie (visible in ps and shell history; prefer --cookie-stdin)
  --cookie-stdin        Read the cookie from stdin (safer for scripts)
  --cookies-file <file> Import cookies.txt, storage_state.json or JSON cookies

%s
  -n, --new             Start a new chat before sending
  -c, --continue        Continue the most recently used chat (alias: --last)
  --session <id>        Use a specific chat id
  --timeout <seconds>   Reply timeout (default 90)
  --limit <n>           History 1-200 (default 30); search 1-1000 (default 10)
  -r, --raw             Print only the reply (automatic when stdout is piped)
  --stdin               Send piped stdin as context before the prompt arguments
  --file <path>         Attach a text file (repeatable); an @path argument works too

%s
  --addr <host:port>    Listen address (default 127.0.0.1:11435; loopback only)
  --api-key <key>       Bearer key (default: MUSE_API_KEY, --api-key-file, then random;
                        visible in shell history/process list - prefer the env or file)
  --api-key-file <file> Read the bearer key from a file (mode 0600 recommended)
  --http <host:port>    With mcp: serve MCP over loopback HTTP instead of stdio
  --log-json            Log one JSON line per HTTP request to stderr (no bodies)
  --insecure-bind-any   Allow a non-loopback --addr (dangerous)
  --rotate              Spread requests over all saved accounts, skipping expired ones
  --queue-wait <secs>   How long a request waits for the busy backend (default 20)
  --emulate-tools       Opt-in prompt-level tool-calling emulation for Chat Completions/
                        Responses/Anthropic: one call per reply, tools not executed server-side,
                        buffer-then-emit streaming (config: serve_emulate_tools)

%s (musechat raw)
  --list                List all known gateway methods
  --param key=value     Fill a {path} placeholder (repeatable)
  --query key=value     Add a query parameter (repeatable)
  --body <json|@f|->    JSON request body; @file reads a file, - reads stdin
  --out <file>          Save the response body instead of printing it

%s (musechat agent; sends file contents to Muse, may violate its terms)
  --yes-i-understand    Accept the notice; required when stdin is not a terminal
  --max-steps <n>       Model replies allowed per task (default 25)
  --command-timeout <s> Kill commands after this many seconds (default 120)
  --dry-run             Read, but only print proposed writes and commands
  --auto-edits          Apply file edits without asking; secrets files still ask (default: ask)
  --allow-safe-commands Run read-only commands (git status/diff/log, ls, dir) without asking
  --allow-broad-root    Allow running in your home directory or a drive root
                        Defaults can come from the [agent] table in config.toml:
                        allow/deny command patterns, max steps, audit log.

%s (musechat <command> --help or musechat help <command> shows one command)
  export                --format md|json|html  --out <dir> (alias --dir)
                        --session <id>        export one chat
                        --all                 export every chat (default when --session is absent)
  search                --dir <folder>  --limit <n>  --remote  --session <id>|--chat <id>
  chats, history        --limit <n>  --json
  rename <chat> <title> --json
  pin/unpin/archive/unarchive/delete <chat>
                        delete asks first; add --yes in scripts; --json is supported
  config show           --json prints the effective configuration as JSON

%s
  --snapshot            With demo: print one rendered frame and exit
  --width N --height N  Frame size for --snapshot (default 110x32)
  --json                Machine-readable output where supported; errors are {"error":...,"code":...}
  --no-color            Disable ANSI colours
  --no-clear            Keep the previous terminal contents on start
  --state-dir <path>    Store session/accounts in this directory
  --verbose             Extra diagnostics
  -h, --help            Show this help
  -v, --version         Show the version

%s
  0    success
  1    runtime error
  2    usage or flag error
  3    not signed in or session expired (run `+"`musechat login`"+`)
  4    network error or timeout
  130  interrupted

%s
`, h("musechat"), resolvedVersion(), h("Usage"), h("Commands"), h("Login options"), h("Chat options"), h("Serve options"), h("Raw options"), h("Agent options"), h("Command options"), h("Global options"), h("Exit codes"), p.paint("dim", "Unofficial project. Not affiliated with Meta. Use at your own risk."))
}

// commandHelpEntry documents one command's usage and options.
type commandHelpEntry struct {
	usage   string
	summary string
	options []string
}

var commandHelp = map[string]commandHelpEntry{
	"login": {
		usage:   "musechat login [--email <address> | --phone <number>] [--browser | --cookie <value> | --cookie-stdin | --cookies-file <file>]",
		summary: "Sign in to Muse and save the session.",
		options: []string{
			"--email <address>      send the code to an email address",
			"--phone <number>       send the code to a phone number",
			"--region <CC>          region for the auth flow (default US)",
			"--label <name>         label for a saved account",
			"--browser              capture the browser session automatically",
			"--cookie <value>       import a hatch_sess cookie (visible in ps and shell history; prefer --cookie-stdin)",
			"--cookie-stdin         read the cookie from stdin",
			"--cookies-file <file>  import cookies.txt, storage_state.json or JSON cookies",
			"--json                 machine-readable result",
		},
	},
	"status": {
		usage:   "musechat status [--json]",
		summary: "Show the signed-in account, VM and current chat (alias: whoami).",
	},
	"chat": {
		usage:   "musechat chat [prompt...] [options]",
		summary: "Send one prompt, or start an interactive chat with no prompt. Read piped input first with --stdin (or a `-` argument); aliases: ask.",
		options: []string{
			"-n, --new              start a new chat before sending",
			"-c, --continue         continue the most recently used chat (alias: --last; not with --new/--session)",
			"--session <id>         use a specific chat id",
			"--timeout <seconds>    reply timeout (default 90)",
			"-r, --raw              print only the reply (automatic when stdout is piped)",
			"--stdin                send piped stdin as context before the prompt arguments",
			"--file <path>          attach a text file (repeatable); @path works too",
			"--json                 machine-readable result",
		},
	},
	"history": {
		usage:   "musechat history [--limit <n>] [--json]",
		summary: "Print the current chat history.",
		options: []string{"--limit <n>  history messages 1-200 (default 30)"},
	},
	"chats": {
		usage:   "musechat chats [--limit <n>] [--json]",
		summary: "List your chats.",
		options: []string{"--limit <n>  chats to show 1-200 (default 30)"},
	},
	"new": {
		usage:   "musechat new [--json]",
		summary: "Start a new chat and make it current.",
	},
	"open": {
		usage:   "musechat open <number|id> [--json]",
		summary: "Switch to a chat from `musechat chats`.",
	},
	"rename": {
		usage:   "musechat rename <chat> <title...> [--json]",
		summary: "Rename a chat (number, id or unique id prefix).",
	},
	"pin": {
		usage:   "musechat pin <chat> [--json]",
		summary: "Pin a chat.",
	},
	"unpin": {
		usage:   "musechat unpin <chat> [--json]",
		summary: "Unpin a chat.",
	},
	"archive": {
		usage:   "musechat archive <chat> [--json]",
		summary: "Archive a chat.",
	},
	"unarchive": {
		usage:   "musechat unarchive <chat> [--json]",
		summary: "Unarchive a chat.",
	},
	"delete": {
		usage:   "musechat delete <chat> [--yes] [--json]",
		summary: "Delete a chat. Asks first; --yes is required in scripts or with --json.",
	},
	"account": {
		usage:   "musechat account <list|current|add|switch|remove> [options]",
		summary: "List and manage saved accounts (aliases: accounts; remove alias: delete).",
		options: []string{
			"account add [--email <address>|--phone <number>] [--label <name>] [--browser|--cookie...]",
			"account switch <number|id|label>",
			"account remove <number|id|label>",
			"--json                 machine-readable result where supported",
		},
	},
	"serve": {
		usage:   "musechat serve [options]",
		summary: "Run a local OpenAI and Anthropic style API on loopback.",
		options: []string{
			"--addr <host:port>     listen address (default 127.0.0.1:11435; loopback only)",
			"--api-key <key>        bearer key (default: MUSE_API_KEY, --api-key-file, or random; argv is visible via ps, prefer --api-key-file)",
			"--api-key-file <file>  read the bearer key from a file",
			"--log-json             log one JSON line per HTTP request to stderr",
			"--insecure-bind-any    allow a non-loopback --addr (dangerous)",
			"--rotate               spread requests over all saved accounts",
			"--queue-wait <secs>    how long a request waits for the backend (default 20)",
			"--emulate-tools        opt-in prompt-level tool-calling emulation for Chat Completions/Responses/Anthropic; one call per reply, tools not executed server-side, buffer-then-emit streaming (config: serve_emulate_tools)",
		},
	},
	"mcp": {
		usage:   "musechat mcp [--http <host:port>] [options]",
		summary: "Run an MCP server on stdio, or over loopback HTTP with --http.",
		options: []string{
			"--http <host:port>     serve MCP over loopback HTTP instead of stdio (default path /mcp)",
			"--api-key <key>        bearer key for --http (default: MUSE_API_KEY, --api-key-file, then random; argv is visible via ps, prefer --api-key-file)",
			"--api-key-file <file>  read the bearer key from a file",
			"--insecure-bind-any    disable the Host (DNS-rebinding) check for --http (dangerous; prints a warning)",
		},
	},
	"raw": {
		usage:   "musechat raw <method> [options]",
		summary: "Call any known Muse gateway method directly (raw --list for methods).",
		options: []string{
			"--list                 list all known gateway methods",
			"--param key=value      fill a {path} placeholder (repeatable)",
			"--query key=value      add a query parameter (repeatable)",
			"--body <json|@f|->     JSON request body; @file reads a file, - reads stdin",
			"--out <file>           save the response body instead of printing it",
		},
	},
	"agent": {
		usage:   "musechat agent <task...> [options]",
		summary: "EXPERIMENTAL coding agent. File tools stay in this folder; approved commands do not. Alias: code.",
		options: []string{
			"--yes-i-understand     accept the notice; required when stdin is not a terminal",
			"--max-steps <n>        model replies allowed per task (default 25)",
			"--command-timeout <s>  kill commands after this many seconds (default 120)",
			"--dry-run              read, but only print proposed writes and commands",
			"--auto-edits           apply file edits without asking; secrets files still ask",
			"--allow-safe-commands  run read-only commands without asking",
			"--allow-broad-root     allow running in your home directory or a drive root",
			"--json                 one event per line on stdout",
		},
	},
	"logout": {
		usage:   "musechat logout [--json]",
		summary: "End the local session (saved accounts stay).",
	},
	"config": {
		usage:   "musechat config <show|init|file|path> [--json]",
		summary: "Inspect or create ~/.muse-cli/config.toml.",
		options: []string{
			"show   show effective settings; --json prints valid JSON",
			"init   create a commented config.toml (never overwrites)",
			"file   print the config file path",
			"path   print the state directory",
		},
	},
	"completion": {
		usage:   "musechat completion <bash|zsh|fish|powershell>",
		summary: "Print a shell completion script.",
	},
	"skill": {
		usage:   "musechat skill [print|install|path] [--dir <skills-dir>]",
		summary: "Print or install the bundled agent skill (default action: print).",
	},
	"export": {
		usage:   "musechat export [--format md|json|html] [--out <dir>] [--session <id> | --all] [--json]",
		summary: "Save chats as Markdown, JSON or HTML. Without --session, all chats are exported (same as --all).",
		options: []string{
			"--format md|json|html  output format (default md)",
			"--out <dir>            output directory (default muse-export); --dir is an alias",
			"--session <id>         export one chat",
			"--all                  export every chat (cannot be combined with --session)",
			"--json                 machine-readable summary",
		},
	},
	"search": {
		usage:   "musechat search <query> [--dir <folder>] [--limit <n>] [--json]\n  musechat search --remote <query> [--limit <n>] [--session <id>|--chat <id>] [--json]",
		summary: "Search exported chats recursively, or your remote chats on Muse with --remote.",
		options: []string{
			"query                  words, \"quoted phrases\" and -excluded terms",
			"--dir <folder>         export folder to search (default muse-export)",
			"--limit <n>            results 1-1000 (default 10)",
			"--remote               search remote Muse chats",
			"--session <id>         with --remote: limit to one chat (--chat is an alias)",
		},
	},
	"init": {
		usage:   "musechat init <bash|zsh|fish|powershell>",
		summary: "Print shell integration, including `mf` to explain and fix the last failed command.",
	},
	"fix": {
		usage:   "musechat fix --cmd <text> [--cmd-env VAR] [--exit N] [--output-file F]",
		summary: "Ask Muse to explain a failed command.",
	},
	"commit": {
		usage:   "musechat commit [--apply] [--all]",
		summary: "Draft a Conventional Commits message from the staged diff (--all stages everything).",
	},
	"demo": {
		usage:   "musechat demo [--snapshot] [--width N] [--height N] [--no-color]",
		summary: "Try the full-screen chat UI on sample data (nothing is sent).",
	},
	"doctor": {
		usage:   "musechat doctor [--online] [--json]",
		summary: "Check setup: version, state dir, session, browsers and network; --online also tests the saved Muse session.",
	},
	"help": {
		usage:   "musechat help [command]",
		summary: "Show the command list, or the detailed usage of one command.",
	},
}

var commandHelpAliases = map[string]string{
	"ask":      "chat",
	"whoami":   "status",
	"code":     "agent",
	"accounts": "account",
}

// helpCommand prints overall help, or one command's help when a topic is given.
func helpCommand(args []string, p painter) error {
	if len(args) == 0 {
		_, _ = fmt.Fprint(os.Stdout, helpText(p))
		return nil
	}
	topic := args[0]
	text, ok := commandHelpText(topic, p)
	if !ok {
		return usagef("unknown command %q. Run `musechat --help` for the full list.", topic)
	}
	_, _ = fmt.Fprint(os.Stdout, text)
	return nil
}

// commandHelpText renders concise help for one command. It returns false for
// an unknown command.
func commandHelpText(name string, p painter) (string, bool) {
	if canonical, ok := commandHelpAliases[name]; ok {
		name = canonical
	}
	entry, ok := commandHelp[name]
	if !ok {
		return "", false
	}
	h := func(text string) string { return p.paint("bold", text) }
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n%s\n\n%s\n  %s\n", h("musechat "+name), entry.summary, h("Usage"), entry.usage)
	if len(entry.options) > 0 {
		fmt.Fprintf(&b, "\n%s\n", h("Options"))
		for _, option := range entry.options {
			fmt.Fprintf(&b, "  %s\n", option)
		}
	}
	fmt.Fprintf(&b, "\n%s\n  %s\n", h("Global options"), "--json  --no-color  --state-dir <path>  --verbose  -h, --help  -v, --version")
	return b.String(), true
}
