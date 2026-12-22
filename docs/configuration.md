# Configuration

`musechat config init` writes a commented, optional `~/.muse-cli/config.toml`. The config file is separate from the state directory and is not moved by `MUSE_STATE_DIR`. `musechat config show` prints the effective values, and `musechat config show --json` is machine-readable. CLI flags override environment variables and the config file.

The binary is `musechat`, while config and state paths keep the `muse-cli` name for compatibility.

## Paths

| What | Default | Override |
| --- | --- | --- |
| Config | `~/.muse-cli/config.toml` | `MUSE_CONFIG` |
| Linux state | `$XDG_STATE_HOME/muse-cli` if set, otherwise `~/.local/state/muse-cli` | `MUSE_STATE_DIR` |
| macOS state | `~/Library/Application Support/muse-cli` | `MUSE_STATE_DIR` |
| Windows state | `%LOCALAPPDATA%\muse-cli` | `MUSE_STATE_DIR` |

`MUSE_STATE_DIR` moves the state directory only, not the config file. Existing installs whose state only exists in the legacy `~/.muse-cli` directory keep using it until the platform state directory exists.

## Environment variables

| Variable | Purpose |
| --- | --- |
| `MUSE_CONFIG` | Path to the config file instead of `~/.muse-cli/config.toml` |
| `MUSE_STATE_DIR` | State directory; does not move the config file |
| `MUSE_BROWSER` | Chromium-based browser executable override for browser session capture |
| `MUSE_API_KEY` | Bearer key for `serve` and HTTP MCP |
| `MUSECHAT_NO_HISTORY=1` | Disable persisted input history for one process |
| `NO_COLOR` | Disable color output (`--no-color` also works) |

## File keys

Every key is optional, and unknown keys are rejected. Config keys mirror the matching command flags. `[agent]` settings (`max_steps`, `command_timeout`, `auto_edits`, `allow_safe_commands`, `audit`, `allow_commands`, `deny_commands`) are documented in [docs/agent.md](agent.md).

| Key | Purpose |
| --- | --- |
| `state_dir` | State directory; empty means the OS default |
| `browser` | Browser name or executable path for `login --browser` |
| `region` | Sign-in region |
| `format` | `text` or `json` |
| `color` | `auto`, `always` or `never` |
| `serve_addr` | Listen address for `serve` |
| `serve_queue_wait` | Maximum wait for a free account slot |
| `serve_api_key_file` | File holding the API key (`MUSE_API_KEY` also works) |
| `serve_emulate_tools` | Enable prompt-level tool-calling emulation |
| `request_timeout` | Longest single Muse reply |
| `startup_retry` | Retry window while a Muse VM reports `startup_not_ready` |
| `proxy` | Optional HTTP/HTTPS proxy for Muse requests |
| `tui_theme` | `auto`, `light` or `dark` |
| `tui_history` | Persist input history (default `true`) |
| `[agent]` | Coding agent defaults; see [docs/agent.md](agent.md) |
