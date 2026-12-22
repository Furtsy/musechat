---
name: musechat
description: Drive a personal Muse (muse.ai) agent from the terminal or a local API. Use when the user wants to ask Muse a question, inspect or continue Muse chats, pipe command output or files to Muse, commit with Muse, run the local OpenAI/Anthropic-compatible server, expose Muse over MCP, or use musechat as a coding agent.
---

# musechat: Muse from the terminal

`musechat` is a single-binary, zero-runtime CLI for a personal muse.ai
account. It speaks the gateway's Noise-XX WebSocket directly, so no browser
needs to stay open. Prefer non-interactive commands (`ask`, `--json`) when
you are an agent; leave `chat` / bare `musechat` to humans.

## Check setup and auth

```bash
musechat --version
musechat status --json       # active account, VM, current chat
musechat doctor              # setup/network checks; add --online to test
musechat doctor --online     # also validates the saved session (exit 3 if rejected)
```

If not signed in or the session expired (exit code 3), the user must choose
one of:

```bash
musechat login --browser
musechat login --cookies-file /path/to/cookies.txt
musechat login --cookie-stdin
```

Never put cookies, tokens, or API keys in shared logs or prompts. Use
`--cookie-stdin` or `--cookies-file` instead of `--cookie` in scripts.

## One-shot prompts and pipes

Piped stdin is read automatically when no prompt arguments are given, and also with an explicit `--stdin` or a literal `-` argument. With prompt arguments present, stdin is not touched unless asked for. Use `--json` for machine-readable output.

```bash
musechat ask --json "Summarize the tradeoffs of SQLite vs Postgres"
git diff | musechat ask --stdin --json "Write a commit message"
musechat ask --file notes.md --json "Extract action items"
musechat ask -n --json "Start a fresh chat and answer here"
musechat ask --session <chat-id> --json "Continue that chat"
```

Useful exit codes: 0 success, 1 runtime error, 2 usage error, 3 auth/session
expired, 4 network/timeout, 130 interrupted. `--timeout <seconds>` changes
the reply timeout (default 90). `--raw` (or piping stdout) prints only the
reply text.

## Chats

```bash
musechat chats --json
musechat history --json [--session <id>] [--limit <n>]
musechat open <number|id>
musechat new
musechat rename <number|id|prefix> "New title"
musechat pin <number|id|prefix>          # also unpin, archive, unarchive
musechat delete <id|prefix> --yes       # --yes needs an id/prefix, not a list number
musechat search --remote "query" --limit 10 [--session <id>] --json
```

Both chat front ends support the same remote controls as slash commands:
`/rename <new title>`, `/pin`, `/unpin`, `/archive`, `/unarchive`,
`/delete --yes` (deletes the open chat and opens a fresh one) and
`/search <query>` (searches all chats). `/delete` always needs the literal
`--yes`; a non-TTY line-mode REPL refuses `/delete` altogether. Both front ends
share the other slash commands too (`/new`, `/chats`, `/open`, `/history`,
`/find`, `/copy`, `/export`, `/status`, `/account`, `/accounts`, `/exit`) and
persist input history in `<state>/tui-history`; disable that with
`tui_history = false` in the config or `MUSECHAT_NO_HISTORY=1`. Non-TTY REPLs
also refuse destructive `/account add`, `/account remove` and `/delete --yes`;
`/account remove` requires `--yes`.

## Files on disk

```bash
musechat export --all --format md --out ./muse-notes
musechat export --session <id> --format json --out ./muse-notes
musechat search "query" --dir ./muse-notes --limit 20
```

`export` writes into the directory given by `--out` (default `./muse-export`);
`search` scans the directory given by `--dir` (same default). The CLI uses the
paths you pass; the MCP `muse_export` and `muse_search` tools confine paths to
the server's working directory.

## Local API server

```bash
musechat serve --addr 127.0.0.1:11435
# bearer key defaults to MUSE_API_KEY, --api-key-file, or a random key
# printed once at startup

musechat serve --rotate   # spread requests over saved accounts
```

The server is loopback-only and exposes OpenAI Chat Completions,
OpenAI Responses, and Anthropic Messages compatible routes under `/v1`
(plus Anthropic `count_tokens` and `GET /v1/models/{id}`), as well as
`/healthz`, `/metrics`, and `/v1/models`.

`musechat serve --emulate-tools` (or `serve_emulate_tools = true`) opts into
prompt-level tool calling: `tools` and tool history are serialized into one
prompt, and a `TOOLCALL:` reply becomes a native tool call for Chat
Completions, Responses or Anthropic Messages. Emulation applies per request
only when tools are declared and `tool_choice` is not `"none"`; only a
whole/final `TOOLCALL:` naming a declared tool becomes a call, and a required
or named `tool_choice` with no call returns `502 tool_call_required` (or an SSE
error event). One call per reply, tools are never executed server-side, clients
must resend full history, and emulated streams start with a `: keepalive` SSE
comment while tool replies are buffer-then-emitted.

```bash
curl -s http://127.0.0.1:11435/v1/chat/completions \
  -H "Authorization: Bearer $MUSE_API_KEY" \
  -H 'Content-Type: application/json' \
  -d '{"model":"muse","messages":[{"role":"user","content":"hello"}]}'
```

By default only text content is accepted in the local API; image parts,
tool/function definitions, `n > 1`, non-text `response_format`, stop
sequences, assistant `tool_calls`/`function_call`, and trailing non-user
messages are rejected with a clear 400 instead of being ignored (with
`--emulate-tools`, `tools` and tool history are accepted via emulation). `X-Muse-Session` pins a request to a chat
id. Requests beyond the concurrency limit wait briefly, then return 429 with
`Retry-After`.

## MCP server

Stdio (default) or loopback HTTP with `--http 127.0.0.1:PORT`:

```bash
musechat mcp
musechat mcp --http 127.0.0.1:11436
```

Tools: `muse_ask`, `muse_chats`, `muse_history`, `muse_search`, `muse_export`.
Inspect the tool JSON schemas with any MCP client or `tools/list`; stdout is
reserved for JSON-RPC. HTTP mode validates Origin, requires bearer auth, and
supports cancellation and progress notifications over SSE.

## Raw gateway access

```bash
musechat raw --list                         # 457 known gateway methods
musechat raw chat.history --query limit=5 --json
musechat raw session.rename --body '{"session_id":"<id>","title":"Notes"}'
```

`raw` is an unsandboxed escape hatch: it calls any bundled method with your
session, including destructive or privileged ones. Use `--param`, `--query`,
`--body JSON|@file|-` and `--out FILE`. Confirm with the user before calling
mutating or destructive methods, and avoid it in unattended agents unless
explicitly allowed.

## Coding helpers

`musechat init bash` is offline shell integration. The other helpers call Muse
and need a signed-in session.

```bash
musechat init bash            # shell integration, e.g. mf after a failed command
musechat fix --cmd 'npm test' --exit 1
musechat commit                # draft a Conventional Commit message from staged changes
musechat commit --apply        # apply the draft and commit
```

The experimental `musechat agent <task...>` edits files in the current folder
and can run commands only with explicit approval flags; read
`docs/agent.md` before enabling it in scripts.
