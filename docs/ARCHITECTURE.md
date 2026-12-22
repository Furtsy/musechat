# Architecture

musechat is one Go binary with several frontends over one chat service. This
page is for contributors who need to change the transport, the state model or
the coding agent. The README explains what the tool does; this page explains
where the pieces live.

![musechat request flow](how-it-works.svg)

## Package map

| Path | Responsibility |
|---|---|
| `cmd/musechat` | Process entry point. Calls `cli.Run` and exits with its code. |
| `internal/cli` | Command dispatch, flags, output, login, `serve`, `mcp`, `agent`, `export`, `search`, `doctor`. |
| `internal/tui` | Bubble Tea chat UI, markdown rendering and terminal sanitization. |
| `internal/chat` | Chat and session service: list, select, send, stream, history. |
| `internal/hatch` | HTTPS bootstrap, VM wake/lease, WebSocket dial, request framing and reconnect logic. |
| `internal/noise` | Noise XX handshake (25519 / AES-GCM / SHA-256) and transport ciphers. |
| `internal/proto` | Protobuf envelope and the HTTP-style JSON messages carried inside it. |
| `internal/auth` | Login flows: email/phone code, browser capture, cookie import. |
| `internal/browser` | Temporary Chromium profile and Firefox cookie extraction. |
| `internal/accounts` | Saved account profiles and switching. |
| `internal/state` | State directory, atomic writes, permissions and schema version. |
| `internal/config` | Optional `~/.muse-cli/config.toml`: defaults for format, color, `serve`, timeouts, proxy, TUI theme and the agent policy/audit. |
| `internal/httpx` | Shared HTTP client behavior and bounded reads. |
| `internal/id` | Session and request identifiers. |
| `internal/textutil` | Terminal-safe text, redaction and single-line helpers. |
| `internal/openaiserver` | Local OpenAI Chat Completions, Responses and Anthropic Messages server, SSE streaming, validation, metrics and optional JSON request logs. |
| `internal/mcpserver` | MCP server over stdio or loopback HTTP exposing `muse_ask`, `muse_chats`, `muse_history`, `muse_search` and `muse_export`, recent chats as Markdown resources, cancellation and progress notifications. |
| `internal/routes` | Embedded 457-route gateway table (vendored MIT metadata) and path expansion for `raw`. |
| `internal/skill` | Embedded agent skill copy installed by `musechat skill`. |
| `internal/agent` | Experimental coding agent: loop, tools, sandbox, review and git helpers. |
| `pkg/muse` | Public Go SDK. It wraps the same chat service for embedders. |
| `examples` | Runnable SDK, OpenAI client, Anthropic client and MCP examples. |
| `scripts` | `install.sh` and `install.ps1`, which verify the release checksum. |
| `packaging` | Homebrew, Scoop and winget templates; prepared, not published yet. |

## Data flow

1. `login` bootstraps against `muse.ai`, obtains a `hatch_sess` cookie and wakes
   or leases a VM. The result is written to `session.json` (0600) in the state
   directory (0700), or to a saved account profile.
2. A chat command opens a single encrypted WebSocket to
   `wss://hatch.metaaivm.com/v1/noise`, performs Noise XX, then sends protobuf
   frames carrying HTTP-style JSON. The VM/gateway identity cached in state
   skips the homepage fetch on later starts. A per-turn `POST /chat/subscribe`
   NDJSON stream hints partial reply text and terminal events (cancellation,
   timeout and overflow send a Reset frame), while `GET /chat/history` remains
   authoritative and is polled immediately with an adaptive 200/400/800 ms
   cadence and a terminal-aware three-read confirmation. WebSocket keepalive
   pings use pong-driven read deadlines to detect half-open connections.
3. `serve` and `mcp` reuse `internal/chat` rather than reimplementing the
   protocol. `serve` is loopback-only by default, authenticates with a bearer
   key, and exposes OpenAI Chat Completions, Responses and Anthropic Messages
   (plus `/v1/models`, health and metrics). `--rotate` pools saved accounts with
   per-account concurrency and queue-wait limits. `mcp` speaks JSON-RPC on
   stdio and keeps logs on stderr so stdout stays clean; `mcp --http` adds a
   loopback-only, bearer-authenticated endpoint with SSE progress events.
   `raw <method>` exposes the bundled 457-route table as an explicit escape
   hatch; `skill` installs the embedded agent instructions.
4. `agent` runs a bounded tool loop. File tools resolve symlinks and stay inside
   the chosen folder; a write is shown as a diff before it is applied. The shell
   is not sandboxed, which is why the agent is opt-in and marked experimental.

## Trust boundaries

- **Server output is untrusted.** Chat titles, messages, IDs, model output and
  tool arguments are sanitized before they reach a terminal or a log line.
  `internal/textutil.Safe` and `SingleLine` are the shared helpers.
- **The state directory is sensitive.** It holds the session cookie and account
  tokens. POSIX files are 0600 and directories 0700; Windows relies on the
  per-user `%LOCALAPPDATA%` ACL. `state.WriteFileAtomic` handles the file mode.
- **Local servers are local.** `serve` refuses a non-loopback bind unless
  `--insecure-bind-any` is set, checks `Host` and `Origin` to blunt DNS
  rebinding, caps request bodies and returns 429 with `Retry-After` when the
  configured concurrency limit or `--queue-wait` is exceeded. `raw` is an
  explicitly unsandboxed gateway escape hatch and is documented as such.
- **The Noise server key is not pinned.** Authenticity rests on TLS to
  `muse.ai` and the notary-token flow; this is documented in `SECURITY.md`.
- **The agent is confined to a folder, not the process.** It refuses a home
  directory or drive root unless explicitly allowed, gates secrets-like files,
  frames tool results with a nonce, and runs git with hooks disabled. Its shell
  commands are real processes; review them before approving.

## Gateway mutation and search routes

The named remote chat commands rely on the bundled route table
(`internal/routes/routes.json`, vendored from `nikships/muse-cli` under MIT) and
on the request and response shapes below:

- `POST /session/rename` takes a flat `{"session_id": "...", "title": "..."}`
  body (title is sent single-line).
- `POST /session/pin`, `/unpin`, `/archive`, `/unarchive` and `/delete` take
  `{"method": "/api/session/<op>", "session_id": "..."}`. A `2xx` delete counts
  only with positive confirmation (`ok: true` or a non-error `result`).
- `GET /chat/search?query=...&limit=...&session_id=...` returns
  `{"hits": [{"session": ..., "chat_event": ..., "snippet": ...}], "has_more": ...}`.

Session mutations require a successful `GET /api/session/list`; an exact,
well-formed session ID is passed through when it is absent from that list (for
example for an archived chat being unarchived). Deletion records a tombstone in
the local state so concurrent or stale processes cannot resurrect the chat on
`state.Save`.

## Tool-calling emulation

`serve --emulate-tools` (`serve_emulate_tools = true`) adds prompt-level tool
calling to Chat Completions, Responses and Anthropic Messages. It is off by
default: without it, requests that declare tools, tool history or `tool_choice`
get the usual `400` (`unsupported_tools` on the OpenAI-shaped routes,
Anthropic's error envelope on `/v1/messages*`). `count_tokens` uses the same
gate and includes the emulation preamble when it is active.

- **Activation:** emulation is enabled per request when the flag is on and the
  request has tools/functions, tool history or an explicit `tool_choice`.
  Inside that path, the `TOOLCALL:` protocol is active only when tools are
  declared and `tool_choice` is not `"none"`. With `tool_choice: "none"`, tool
  definitions and history are serialized with a plain-text hint, the preamble
  is omitted, reply parsing is off, and the response streams live as text.
- **Prompt:** the prompt holds the system/developer text, an optional preamble
  describing the one-line `TOOLCALL:{"name":"...","arguments":{...}}` protocol,
  the compact JSON tool definitions, a one-line hint derived from
  `tool_choice`, and the transcript. Untrusted transcript text is sanitized:
  line endings are normalized, continuation lines are indented, and literal
  `TOOLCALL:`/`TOOL_CALL:` markers are escaped so embedded content cannot forge
  a transcript turn or a call. Caps return `unsupported_tools` errors: at most
  64 tools, 64 KiB of serialized definitions and 32 KiB per tool result
  (truncated).
- **Parsing:** only a `TOOLCALL:`/`TOOL_CALL:` marker that starts the trimmed
  reply (optionally inside a code fence) or the last marker at line start,
  followed by a JSON object that consumes the rest of the reply, is considered;
  trailing prose or a malformed final marker fails the parse. A call must name
  a declared tool, and the specifically required tool when `tool_choice` names
  one. Anything else stays plain text. At most one call per reply; tools are
  never executed server-side. `tool_choice: "required"` or a named tool with no
  valid call returns `502` with code `tool_call_required` (or an SSE error
  event on streams); the same `502` comes back when `tool_choice` asks for a
  call but no tools are declared.
- **Streaming:** active emulation cannot stream token-by-token, so the backend
  reply is buffered and then emitted as the native text or tool-call SSE
  sequence, after an early `: keepalive` comment commits the headers. Plain-text
  requests and `tool_choice: "none"` keep the normal live streaming path.
- **Sessions:** clients resend the full conversation every turn and the whole
  transcript is reserialized into the prompt. When reusing `X-Muse-Session`,
  send only the new turn, otherwise earlier turns reach Muse twice.

## Tests

Tests need no live Muse account and make no outbound network calls (they pass
with a dead proxy configured); `httptest` covers HTTP behavior. A few tests
read the host: `doctor` and browser detection look at installed browsers and
`PATH`, and the shell-snippet tests run whichever of bash, zsh, fish and
PowerShell is installed (missing ones are skipped). Protocol tests use synthetic fixtures. OS-specific files use
build tags. The normal gate is:

```sh
gofmt -l .          # must print nothing
go test ./...
go vet ./...
```

CI additionally runs `-race` on Linux and macOS, `-shuffle=on`, a tidy check,
`golangci-lint`, `govulncheck`, a GoReleaser config check and a snapshot build.
