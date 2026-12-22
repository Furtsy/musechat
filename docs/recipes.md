# Recipes

Copy-paste setups for common clients. Sign in once first by running `musechat`;
every recipe below reuses the saved session.

Each recipe is marked **Verified** (run end to end against a live Muse account,
with the client version named) or **Config only** (the steps follow the client's
documented configuration, but that client was not run).

## Claude Code (MCP)

**Verified** with Claude Code 2.1.346.

```sh
claude mcp add musechat -- musechat mcp
```

Then ask Claude Code to use `muse_ask`, `muse_chats`, `muse_history`,
`muse_search` or `muse_export`, or open a recent chat as a resource
(`muse://chat/<id>`). To share the
setup with a team, put this in `.mcp.json` at the repository root:

```json
{ "mcpServers": { "musechat": { "command": "musechat", "args": ["mcp"] } } }
```

## Cursor (MCP)

**Config only.** Add the same entry to `~/.cursor/mcp.json`, or to
`.cursor/mcp.json` in a project:

```json
{ "mcpServers": { "musechat": { "command": "musechat", "args": ["mcp"] } } }
```

MCP over stdio runs on your machine, so this works. Cursor's own model requests
come from Cursor's servers and cannot reach `musechat serve` (see below).

## MCP over HTTP

**Config only** for third-party clients; the loopback HTTP transport itself
(bearer auth, `GET /healthz`, streamable HTTP) is covered by the repository's
tests. Stdio is the default and needs no port. For clients that speak streamable
HTTP, serve the same five tools and chat resources on loopback:

```bash
musechat mcp --http 127.0.0.1:11436
```

Point the client at `http://127.0.0.1:11436/mcp` with
`Authorization: Bearer $MUSE_API_KEY` (or the key printed at startup). The
endpoint is loopback-only, accepts SSE for progress events, and exposes
`GET /healthz`.

## Codex (MCP)

**Verified** with Codex CLI 0.167.0. In `~/.codex/config.toml`:

```toml
[mcp_servers.musechat]
command = "musechat"
args = ["mcp"]
```

## Any OpenAI or Anthropic SDK (local endpoint)

**Verified** with the official `openai` and `anthropic` Python SDKs: model list,
chat, streaming and a rejected bad key.

```sh
musechat serve                      # prints a random API key once, on stderr
# or keep the key out of argv:
# export MUSE_API_KEY="$(openssl rand -hex 24)" && musechat serve
```

```python
from openai import OpenAI

client = OpenAI(base_url="http://127.0.0.1:11435/v1", api_key="<the key serve printed>")
reply = client.chat.completions.create(
    model="muse",
    messages=[{"role": "user", "content": "Explain the Noise XX handshake in 3 bullets"}],
)
print(reply.choices[0].message.content)
```

For the Anthropic SDK, set `base_url="http://127.0.0.1:11435"`; it sends the key
as `x-api-key`.

Requests run one at a time (`429` with `Retry-After` when busy). Each request uses
a fresh side chat unless you send the header `X-Muse-Session: <id>`.

## Open WebUI and Continue (local endpoint)

**Open WebUI: Verified.** Started with `OPENAI_API_BASE_URL` pointing at
`musechat serve`, it listed the `muse` model and returned a live Muse reply to a
chat request through its own API. **Continue: Verified** with the Continue CLI
(`cn` 1.5.47): the `config.yaml` below returned a live Muse reply to `cn -p`. The
editor extensions were not run. Both accept an OpenAI-compatible base URL, which
`musechat serve` provides.

Continue, in `config.yaml`:

```yaml
models:
  - name: Muse
    provider: openai
    model: muse
    apiBase: http://127.0.0.1:11435/v1
    apiKey: <the key serve printed>
```

Open WebUI: Admin Settings, Connections, add an OpenAI connection with URL
`http://127.0.0.1:11435/v1` and the key, or start it with
`OPENAI_API_BASE_URL=http://127.0.0.1:11435/v1` and `OPENAI_API_KEY=<key>`.

> [!WARNING]
> `musechat serve` listens on loopback only. A client running inside Docker or on
> another machine cannot reach `127.0.0.1` of your host. Passing
> `--addr 0.0.0.0:11435 --insecure-bind-any` (or one interface's address) lifts
> that limit, but anything that can reach the port can then spend your Muse
> session, so use it only on a network you trust and keep the API key secret.

## Shell pipelines

**Verified** on Windows (PowerShell). The bash, zsh and fish snippets are covered
by the CLI tests.

```sh
git diff --staged | musechat ask -r --stdin "Write a commit message"   # -r: bare reply
musechat commit            # draft a Conventional Commits message from the staged diff
musechat commit --apply    # draft it and commit
echo "hello" | musechat ask            # no prompt arguments: stdin is the prompt
musechat chats --json                  # machine-readable output
```

Explain and fix the last failed command with the `mf` helper:

```sh
eval "$(musechat init bash)"                                  # zsh: eval "$(musechat init zsh)"
musechat init fish | source                                   # fish
musechat init powershell | Out-String | Invoke-Expression     # PowerShell
mf                                                            # after a command failed
```

## Export and search your chats

**Verified.**

```sh
musechat export --all --format md --out ./muse-chats
musechat search '"noise handshake"' --dir ./muse-chats   # quotes inside quotes: exact phrase
```

Exports hold your conversations but never your session or credentials.
