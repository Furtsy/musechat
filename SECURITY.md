# Security

## Reporting

The preferred private channel is GitHub's **Report a vulnerability** form (Security tab); private vulnerability reporting must be enabled in the repository settings for it to appear. Do not post credentials, session files or exploit details in an issue. This is an unofficial, pre-1.0 project: fixes go to the latest release only, with no guaranteed response time.

## What the CLI stores

`session.json` and `accounts/*.json` in the state directory hold your `hatch_sess`
cookie and tokens. Anyone who can read them can act as you. State files are
written `0600` and the state directory `0700` on POSIX; Windows relies on the
per-user `%LOCALAPPDATA%` ACL.
The default state directory is `%LOCALAPPDATA%\muse-cli` on Windows,
`~/Library/Application Support/muse-cli` on macOS, and `$XDG_STATE_HOME/muse-cli`
(or `~/.local/state/muse-cli`) on Linux. `MUSE_STATE_DIR` overrides it; an
existing install whose state only exists in the legacy `~/.muse-cli` keeps using
that directory until the new location exists.
Every sign-in is also kept as a saved profile under `accounts/`. `musechat logout`
removes only the active `session.json` and leaves that profile, so your credentials
stay on disk; `musechat account remove <n>` deletes a saved profile. Browser
capture is always explicit, and temporary copies and profiles are deleted
afterwards. If a credential leaks, revoke it at muse.ai; deleting a commit does
not.

## Trust model

The Noise server key and attestation bundle are not pinned or verified.
Authenticity rests on TLS to `muse.ai` and the notary-token flow. A compromised
upstream could read your session.

`musechat raw <method>` is an unsandboxed escape hatch: it calls any method in
the bundled route table (currently 457 methods, including undocumented,
destructive or privileged ones) with your signed-in session. Treat it as a
user-directed tool, not something to grant to autonomous agents by default; if
an agent has shell access, deny `musechat raw` in its command policy unless you
intend to allow it.

## Known limitations

These are understood and not yet fixed. They are listed so you can judge the
risk before using the tool.

- **MCP clients act with your session.** Any client connected to `musechat mcp`
  can act with your session: spend requests, list/search chats and write
  exports; MCP `muse_export` and `muse_search` confine paths to the server's
  working directory. Connect only clients you trust.
- **Chromium sign-in uses a temporary loopback DevTools port.** While Chromium
  login runs, the browser exposes an unauthenticated DevTools endpoint on a
  random loopback port until sign-in finishes (up to 5 minutes), so another
  process running as the same local user during sign-in could attach and read
  the browser's cookies. Firefox capture and manual cookie import do not use it.
- **Browser cookie capture keeps only `hatch_sess`.** Other `muse.ai` cookies
  are discarded, and cookie domain/path metadata is not stored. If you export
  cookies manually or from another client, prefer importing only `hatch_sess`.
- **The `raw` escape hatch is unsandboxed.** It can call destructive or
  privileged gateway methods with your session; it is meant for explicit
  user-directed use, not unattended agents.
- **Release integrity depends on GitHub.** The archives and `checksums.txt`
  come from the same release. Release builds also attach a keyless cosign bundle
  to the checksum file (`checksums.txt.sigstore.json`) and each archive has an
  SBOM; verify with [`docs/install.md`](docs/install.md). A compromised GitHub
  account or release workflow can still publish a malicious release, so check
  the certificate identity and the transparency log.
- **The coding agent's folder sandbox is not a security boundary against other
  local processes.** It checks paths before opening them. A local process that
  swaps a path component for a symlink between the check and the open, or a hard
  link created inside the folder to a file outside it, can get past the sandbox
  and the secret-file list. The agent asks before every write and command, but
  reads inside the folder are not interactive. Run it only in folders you
  control, and do not treat it as a sandbox for untrusted code.
- **State files are locked across `musechat` processes** for session,
  recent-chat and REPL input-history writes: concurrent saves are serialized and
  merged, deleted-chat tombstones and an explicit cleared current chat survive a
  stale process saving an older state, so a `logout` in one process is not
  undone by another process. The saved-account index (`accounts.json`) is still
  rewritten without that lock, so two simultaneous `login`, `account` or
  `logout` commands in separate terminals can lose one account-list change.
- **Persisted input history is plaintext.** Full-screen and line-mode sessions
  append prompts to `<state>/tui-history` (`0600`, newest 200 entries) by
  default. Prompts can contain pasted secrets; disable persistence with
  `tui_history = false` in the config or `MUSECHAT_NO_HISTORY=1`. In the
  line-mode REPL, `/account remove` requires an explicit `--yes` on a terminal
  and destructive account slash commands are refused when stdin is not a TTY.
- **Tool-calling emulation is prompt-level.** With `serve --emulate-tools`, tool
  definitions and tool results supplied by the client are serialized into the
  text prompt sent to Muse. The server never executes tools; tool output is
  untrusted prompt input and can influence the model. Transcript lines indent
  embedded text and escape literal `TOOLCALL:` markers, and a parsed call must
  name a declared tool, but prompt injection is still not eliminated. Emulation
  is off by default, only activates when tools are declared with `tool_choice`
  other than `"none"`, and requests with tools are rejected without it.

## Scope

In scope: credential leaks, unsafe file permissions, request or terminal-escape
injection, vulnerable dependencies, auth-flow mistakes, and misuse of `raw` or
local server defaults. Out of scope: bugs in Muse itself, account bans,
destructive actions you explicitly requested through `musechat raw`, and attacks
that need your session file.
