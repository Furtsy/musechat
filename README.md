<p align="center"><img src="docs/hero.png" alt="musechat — Muse in your terminal. One static Go binary." width="1040"></p>

<p align="center">
  <a href="https://github.com/Furtsy/musechat/actions/workflows/test.yml"><img src="https://github.com/Furtsy/musechat/actions/workflows/test.yml/badge.svg" alt="test"></a>
  <a href="https://github.com/Furtsy/musechat/releases/latest"><img src="https://img.shields.io/github/v/release/Furtsy/musechat?display_name=tag" alt="release"></a>
  <a href="https://pkg.go.dev/github.com/Furtsy/musechat/pkg/muse"><img src="https://pkg.go.dev/badge/github.com/Furtsy/musechat/pkg/muse.svg" alt="Go Reference"></a>
  <img src="https://img.shields.io/badge/go-1.26%2B-00ADD8?logo=go&amp;logoColor=white" alt="Go 1.26+">
  <img src="https://img.shields.io/badge/platform-linux%20%7C%20macOS%20%7C%20Windows-5b6b82" alt="Linux, macOS and Windows">
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-blue.svg" alt="License: MIT"></a>
</p>

**Terminal chat, pipes, an MCP server and a local OpenAI/Anthropic-compatible API for Meta's [muse.ai](https://muse.ai), in one static Go binary.**

`musechat` is an unofficial client that signs in to your own consumer Muse account. It needs no Node or Python, and there is no relay server in between.

- Chat in a full-screen TUI or a line-mode REPL, with persistent input history, remote chat management and search.
- Run one-shot prompts from scripts or pipes with `ask`, `commit` and `fix`, text attachments, and Markdown or `--json` output.
- Connect local apps through `serve` (an OpenAI/Anthropic-compatible gateway), MCP clients through `mcp`, embed the Go SDK, or use raw gateway access (advanced).

> [!WARNING]
> **Unofficial and early.** It uses an undocumented consumer protocol that can change, and automating a consumer account may violate Muse's and Meta's terms, and your account may be suspended or banned. Use your own account. Not affiliated with Meta; Muse and Meta are trademarks of their owners. `serve` and `agent` are experimental; `serve` is loopback-only by default.

<p align="center"><img src="docs/demo.gif" alt="musechat full-screen TUI running the built-in demo mode" width="760"></p>
<p align="center"><sub><code>musechat demo</code> — the full-screen UI on sample data. Nothing is sent.</sub></p>

**Jump to:** [Quick start](#quick-start) · [What you can do](#what-you-can-do) · [Gateway](#local-openai--anthropic-compatible-gateway) · [MCP](#mcp-server-and-agent-skill) · [Go SDK &amp; raw](#go-sdk-and-raw-gateway-access) · [Agent](#coding-agent-experimental) · [Privacy](#privacy-data-and-limits) · [Docs](#documentation-and-development)

## Quick start

macOS / Linux:

```sh
curl -fsSL https://raw.githubusercontent.com/Furtsy/musechat/main/scripts/install.sh | sh
```

Windows PowerShell:

```powershell
irm https://raw.githubusercontent.com/Furtsy/musechat/main/scripts/install.ps1 | iex
```

Then:

```sh
musechat demo                  # try the full-screen UI on sample data, no account needed
musechat login                 # sign in once (first `musechat` also offers sign-in)
musechat                       # full-screen chat; /help lists every command
git diff | musechat ask --stdin "commit message"
musechat serve                 # loopback gateway on http://127.0.0.1:11435
musechat doctor --online       # verify setup and the saved session (exit 3 if Muse rejects it)
```

Setup problems and common errors: [docs/troubleshooting.md](docs/troubleshooting.md).

Prebuilt binaries for Linux, macOS and Windows need no Go. From source, use Go 1.26+:

```sh
go install github.com/Furtsy/musechat/cmd/musechat@latest
```

Try the demo without installing: `go run github.com/Furtsy/musechat/cmd/musechat@latest demo` (Go 1.26+).

`musechat login` supports browser session capture (Firefox or an isolated Chromium profile), email/phone codes, and cookie import (`--cookie-stdin`, `--cookies-file`, `--cookie`). Firefox capture needs the `sqlite3` command; the other methods do not. Saved accounts live under your local state directory, never in the repo. Install details, Docker, package-manager plans and archive verification are in [docs/install.md](docs/install.md).

## What you can do

<p align="center"><img src="docs/ecosystem.svg" alt="Diagram: musechat's terminal UI, scripts, OpenAI and Anthropic SDKs, MCP clients and the Go SDK all use one musechat binary in-process or over a loopback surface (gateway :11435, optional HTTP MCP :11436), which talks to Muse over an authenticated Noise XX WebSocket." width="1000"></p>

Every mode runs from the same binary. The HTTP endpoints bind to `127.0.0.1` by default (gateway on `:11435`, optional MCP on `:11436`):

```sh
# Chat in the terminal
musechat                                        # full-screen TUI; /help lists every command
musechat ask --file notes.md "extract action items"
musechat ask -c "and one more thing"          # continue the most recently used chat (alias: --last)

# Script one-shot prompts
git diff | musechat ask --stdin "commit message"
musechat commit
musechat fix --cmd "npm test" --exit 1

# Point SDKs and apps at the loopback gateway
musechat serve

# Use Muse inside agents
musechat mcp
musechat skill install
```

Useful shell pieces:

```sh
musechat completion bash > ~/.local/share/bash-completion/completions/musechat  # shell completion (also completes chat ids)
eval "$(musechat init bash)"                                                    # defines mf: explain and fix the last failed command
musechat export --all --format html                                            # archive chats locally
musechat search --remote "migration plan" --limit 10                           # search chats on the account
musechat rename 3 "Migration notes"                                            # chat ops: number, id or unique prefix
musechat delete <session-id> --yes                                             # also pin, unpin, archive, unarchive
```

Remote `delete` is strict: `--yes` needs an exact session id, not a list number.

## Chat, accounts and line mode

```sh
musechat account add                   # sign in and save another account
musechat account switch <n|id|label>   # switch the active account
musechat logout                        # end the local session; saved accounts stay
```

Slash commands, account management, text attachments and input history are in [docs/usage.md](docs/usage.md).

## Local OpenAI & Anthropic compatible gateway

`musechat serve` exposes your signed-in Muse account on loopback (`127.0.0.1:11435`) with a bearer key (`MUSE_API_KEY`, `--api-key-file`, or one generated and printed for you). It serves OpenAI Chat Completions and Responses plus the Anthropic Messages API, with streaming.

```sh
export MUSE_API_KEY=$(openssl rand -hex 24)
musechat serve

# in a second terminal, with the same MUSE_API_KEY:
export OPENAI_BASE_URL=http://127.0.0.1:11435/v1 OPENAI_API_KEY="$MUSE_API_KEY"
export ANTHROPIC_BASE_URL=http://127.0.0.1:11435 ANTHROPIC_API_KEY="$MUSE_API_KEY"

curl -sS http://127.0.0.1:11435/v1/chat/completions \
  -H "Authorization: Bearer $MUSE_API_KEY" -H "Content-Type: application/json" \
  -d '{"model":"muse","messages":[{"role":"user","content":"hello"}]}'
```

Tools without emulation, images, `n > 1`, stop sequences and non-text formats get a `400`; sampling fields such as `temperature` and `max_tokens` are accepted and ignored. Tool calling is opt-in emulation and token counts are estimates. `--insecure-bind-any` exposes `serve` beyond loopback and lifts its Host check. Endpoints, limits and security flags: [docs/gateway.md](docs/gateway.md).

## MCP server and agent skill

```sh
musechat mcp                          # stdio MCP server for Claude Desktop, Cursor, Codex, etc.
musechat mcp --http 127.0.0.1:11436   # loopback HTTP MCP; bearer key required (generated and printed once, or MUSE_API_KEY / --api-key-file)
musechat skill install                # install the bundled skill into ~/.agents/skills/musechat/
```

Add it to an MCP client:

```json
{ "mcpServers": { "musechat": { "command": "musechat", "args": ["mcp"] } } }
```

Claude Code users can add it with `claude mcp add musechat -- musechat mcp`.

Tools: `muse_ask`, `muse_chats`, `muse_history`, `muse_search` and `muse_export`, plus recent-chat resources. The HTTP transport requires `Authorization: Bearer <key>`. `musechat skill` prints or installs the bundled [agent skill](skills/musechat/SKILL.md).

## Go SDK and raw gateway access

Programmatic Go access lives in [`pkg/muse`](pkg/muse):

```go
c, err := muse.New() // uses the session saved by `musechat login`; or muse.WithStateDir(dir) / muse.WithCookie(...)
if err != nil {
	log.Fatal(err)
}
defer c.Close()
reply, err := c.Ask(ctx, "hello", muse.NewChat())
fmt.Println(reply.Text)
```

See [docs/sdk.md](docs/sdk.md) for options, errors and history helpers.

The raw gateway is an advanced, unsandboxed escape hatch: the consumer gateway exposes hundreds of methods, and `musechat raw` reaches every known route without waiting for a named command:

```sh
musechat raw --list                              # 457 methods: name, HTTP verb, path
musechat raw chat.history --query limit=5
musechat raw session.rename --body '{"session_id":"…","title":"Release notes"}'
```

Fill `{path}` placeholders with repeated `--param k=v`, add query parameters with `--query k=v`, and send JSON with `--body JSON|@file|-`. `--out FILE` saves the response. Route metadata in `internal/routes/routes.json` is vendored from [nikships/muse-cli](https://github.com/nikships/muse-cli) under MIT and attributed in `THIRD_PARTY_NOTICES.md`. `raw` is unsandboxed and can call destructive or privileged methods with your session; see [SECURITY.md](SECURITY.md).

## Coding agent (experimental)

`musechat agent "<task>"` is a bounded local coding tool loop. File reads and writes are confined to the working folder; shell commands need approval unless you opt into the read-only safe allowlist, and approved commands are not sandboxed — the confinement is not a process boundary. Writes and commands ask first unless you opt in, non-interactive runs require `--yes-i-understand`, and `[agent]` → `audit = true` appends each executed command to `<state>/agent-audit.jsonl`. Read [docs/agent.md](docs/agent.md) before using it.

## Privacy, data and limits

- Your `hatch_sess` session and saved accounts live in your local state directory (mode 0600 on Linux and macOS, your per-user folder on Windows; never in the repo). `musechat` contacts only Muse's endpoints plus an optional proxy you configure; no telemetry is collected.
- `serve` binds loopback by default; `--insecure-bind-any` exposes it beyond loopback and lifts its Host check. The HTTP MCP server always stays on loopback: `musechat mcp --http` rejects non-loopback hosts, and `--insecure-bind-any` there only lifts the Host check. Both require a bearer key. `/metrics` and `--log-json` never record message bodies or credentials. The gateway forwards text and emulated tool definitions/results only to Muse; it does not execute tools.
- `serve` and `mcp` send only what you invoke. `agent` additionally sends the project files it reads and their context to Muse; secret-like files need explicit approval.
- Input history is plain text in `<state>/tui-history`; opt out with `tui_history = false` or `MUSECHAT_NO_HISTORY=1`. `logout` removes the local session but leaves saved account profiles until `musechat account remove`.
- Limits: consumer Muse accounts only; text-only attachments; token counts are estimates; one in-flight request per account unless `--rotate` spreads across accounts; the protocol is undocumented and can break; `serve` and `agent` are experimental. The raw gateway is unsandboxed.

More protocol details: [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) and [SECURITY.md](SECURITY.md).

## Configuration

`musechat config init` writes an optional `~/.muse-cli/config.toml`; config and state paths keep the `muse-cli` directory name for compatibility. Flags override config and environment. Paths and environment variables: [docs/configuration.md](docs/configuration.md).

## How it works

<p align="center"><img src="docs/how-it-works.svg" alt="Four steps: a client asks; musechat validates and prepares with private local state; it opens a Noise XX WebSocket to Muse with your account; replies stream back as Markdown, SSE, MCP progress or tool-call blocks." width="980"></p>

`musechat` signs in like the web client, bootstraps the session, then speaks protobuf to the gateway over a Noise-encrypted WebSocket. Replies stream live; chat history polling supplies the final message when live events stop. See [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) for the protocol notes and safety model.

## Documentation and development

```sh
go build ./cmd/musechat
go test -shuffle=on ./...
go vet ./...
```

Guides: [docs/install.md](docs/install.md) · [docs/usage.md](docs/usage.md) · [docs/gateway.md](docs/gateway.md) · [docs/configuration.md](docs/configuration.md) · [docs/sdk.md](docs/sdk.md) · [docs/recipes.md](docs/recipes.md) · [docs/troubleshooting.md](docs/troubleshooting.md) · [docs/agent.md](docs/agent.md) · [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) · [docs/releasing.md](docs/releasing.md) · [packaging/README.md](packaging/README.md) · [CONTRIBUTING.md](CONTRIBUTING.md) · [SECURITY.md](SECURITY.md) · [SUPPORT.md](SUPPORT.md). Releases are built with GoReleaser, SBOMs and keyless cosign signatures.

- Bugs and feature requests: [issues](https://github.com/Furtsy/musechat/issues)
- Questions and ideas: [discussions](https://github.com/Furtsy/musechat/discussions)
- Security reports: [SECURITY.md](SECURITY.md)

## Credits and license

Route metadata in `internal/routes/routes.json` is vendored from [nikships/muse-cli](https://github.com/nikships/muse-cli), Copyright (c) 2026 Nik Ships, under the MIT license (full text in `THIRD_PARTY_NOTICES.md` and `LICENSES/nikships-muse-cli.txt`). Apart from that, no third-party client code is included.

MIT. See [LICENSE](LICENSE).
