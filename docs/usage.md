# Chat, accounts and line mode

```sh
musechat logout                        # end the local session; saved accounts stay
musechat account add                   # sign in and save another account
musechat account switch <n|id|label>   # switch the active account
musechat account remove <n|id|label>   # remove saved credentials
```

## Slash commands

The full-screen UI and the line-mode REPL (piped stdin or a dumb terminal) share the same slash commands:

- `/new`, `/chats`, `/open`, `/history`, `/find`
- `/retry` (alias `/regen`, full-screen UI)
- `/copy [N|all]`, `/export`
- `/status`, `/account`, `/accounts`
- `/rename <title>`, `/pin`, `/unpin`, `/archive`, `/unarchive`, `/delete --yes`
- `/search <query>`, `/exit`

`/copy` (same as `/copy 1`) copies the last non-empty code block of the latest reply, `/copy N` copies the Nth block from the end of the latest reply, and `/copy all` copies the whole reply. It uses OSC 52 and falls back to `wl-copy`, `xclip`, `xsel` or `pbcopy`.

## Terminal title and chat commands

The full-screen UI sets the terminal title to `musechat — <chat>`. Chat commands act on the open chat: `/rename` retitles it, `/delete --yes` deletes it and starts a fresh chat, and `/search` searches your remote chats.

## Input history

Input history is stored in `<state>/tui-history` (mode 0600, cross-process locked). Disable it with `tui_history = false` or `MUSECHAT_NO_HISTORY=1`.

## Non-TTY sessions

Non-TTY sessions refuse destructive account commands and unconfirmed `/account remove` or `/delete --yes`.

## Attachments

Files (`--file` or an `@path` argument) are **text only**, UTF-8, up to 10 files, 1 MiB each and 2 MiB total; binary/NUL content is refused. Images, video and audio attachments are not sent by `ask` yet.
