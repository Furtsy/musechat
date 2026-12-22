# Troubleshooting

Run `musechat doctor` first; `musechat doctor --online` also tests the saved
session against Muse.

## Firefox sign-in asks for `sqlite3`

`musechat login --browser` reads a Firefox profile's cookies through the
`sqlite3` CLI and needs version 3.33 or newer (`-json` output). Install it
(`apt install sqlite3`, `brew install sqlite` or
`winget install SQLite.SQLite`), or use `musechat login --cookie-stdin` or a
Chromium-based browser.

## `startup_not_ready` errors

An idle Muse VM answers 502/503 `startup_not_ready` while it wakes up. The
prompt was refused, not processed, so sending it again is safe. `musechat`
retries for up to 45 seconds first; if it still fails, wait a moment and
retry.

## `doctor --online` exits with code 3

Exit code 3 means Muse rejected the saved session. Sign in again:

```bash
musechat login
```

When you are signed out, `doctor --online` prints a warning, makes no network
call and does not exit 3.

## 429 / "Muse is busy with another request"

`serve` runs one request at a time per account. Extra requests wait up to
`--queue-wait` seconds (default 20), then get HTTP 429. Retry, raise
`--queue-wait`, or spread work over saved accounts with `--rotate` (needs at
least two accounts; add one with `musechat account add`).

## `serve` or `mcp --http` is unreachable from another machine

Both bind loopback (`127.0.0.1`) by default. `serve --addr` accepts a
non-loopback address only with `--insecure-bind-any`, which also lifts the
Host header check; anyone with the bearer key can then spend your account. The
HTTP MCP transport always binds loopback, and `--insecure-bind-any` on `mcp`
only lifts its Host check.

In Docker, the default command is the stdio `mcp` server: pass `-i` so it can
read stdin, and mount a volume at `/state` so the sign-in survives restarts.

## Behind a proxy

Set `proxy = "http://127.0.0.1:8080"` in `~/.muse-cli/config.toml` (an
`http://` or `https://` URL), or leave it empty and use `HTTPS_PROXY`.
`musechat doctor` shows the configured proxy with credentials redacted.
