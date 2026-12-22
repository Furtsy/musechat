package cli

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/Furtsy/musechat/internal/accounts"
	"github.com/Furtsy/musechat/internal/auth"
	"github.com/Furtsy/musechat/internal/chat"
	"github.com/Furtsy/musechat/internal/hatch"
	"github.com/Furtsy/musechat/internal/id"
	"github.com/Furtsy/musechat/internal/state"
	"github.com/Furtsy/musechat/internal/textutil"
	"github.com/Furtsy/musechat/internal/tui"
	"golang.org/x/term"
)

const (
	defaultHistoryLimit = 30
	maxHistoryLimit     = 200
	maxChatTitleLen     = 64
)

func statusCommand(st *state.State, f flags, p painter) (int, error) {
	if !st.LoggedIn() {
		printResult(f, map[string]any{"logged_in": false}, "Not logged in. Run `musechat login`.\n")
		return exitAuth, nil
	}
	if f.has("json") {
		printJSON(state.PublicState(*st))
		return 0, nil
	}
	viewer := ""
	if st.ViewerID != "" {
		viewer = " as " + p.paint("bold", textutil.Safe(st.ViewerID))
	}
	_, _ = fmt.Fprintf(os.Stdout, "%s Local session%s\n  VM:      %s\n  Session: %s\n  Chats:   %d tracked locally\n  State:   %s\n",
		p.paint("green", "✓"), viewer, textutil.Safe(cmp.Or(st.VMID, "(not assigned yet)")), textutil.Safe(cmp.Or(st.CurrentSession, "(new on first message)")), len(st.Sessions), state.Path())
	return 0, nil
}

func chatsCommand(st *state.State, f flags, p painter, log func(string, string)) error {
	limit, err := f.intInRange("limit", 1, maxHistoryLimit, defaultHistoryLimit)
	if err != nil {
		return err
	}
	return withSessionConnection(st, f, log, func(_ *hatch.Client, service *chat.Service) error {
		sessions, err := service.ListSessions()
		if err != nil {
			return err
		}
		if len(sessions) > limit {
			sessions = sessions[:limit]
		}
		if f.has("json") {
			public := make([]map[string]string, 0, len(sessions))
			for _, session := range sessions {
				public = append(public, map[string]string{"session_id": session.SessionID, "title": session.Title, "updated_at": session.UpdatedAt})
			}
			printJSON(public)
			return nil
		}
		if len(sessions) == 0 {
			_, _ = fmt.Fprintln(os.Stdout, "No chats yet. Run `musechat chat hello`.")
			return nil
		}
		for index, session := range sessions {
			mark := " "
			if session.SessionID == st.CurrentSession {
				mark = p.paint("green", "*")
			}
			title := chatListTitle(session.Title)
			_, _ = fmt.Fprintf(os.Stdout, "%s %2d. %s  %s %s\n", mark, index+1, title, p.paint("dim", textutil.SingleLine(session.SessionID)), p.paint("dim", timestamp(session.UpdatedAt)))
		}
		return nil
	})
}

// chatListTitle makes a server title safe for one line of the chat list, cut
// to maxChatTitleLen characters (not bytes, so no rune is split).
func chatListTitle(title string) string {
	title = textutil.SingleLine(title)
	if runes := []rune(title); len(runes) > maxChatTitleLen {
		return string(runes[:maxChatTitleLen])
	}
	return title
}

func openCommand(st *state.State, f flags, rest []string, p painter, log func(string, string)) error {
	if len(rest) == 0 {
		return usagef("usage: musechat open <number|session-id>")
	}
	return withConnection(st, f, log, func(_ *hatch.Client, service *chat.Service) error {
		chosen, err := service.Open(rest[0])
		if err != nil {
			return err
		}
		printResult(f, map[string]string{"session_id": chosen.SessionID, "title": chosen.Title},
			"Opened %s (%s)\n", p.paint("bold", textutil.SingleLine(cmp.Or(chosen.Title, "Untitled"))), textutil.Safe(chosen.SessionID))
		return nil
	})
}

func newCommand(st *state.State, f flags, p painter) error {
	sessionID := id.New()
	st.CurrentSession = sessionID
	if err := state.Save(st); err != nil {
		return err
	}
	printResult(f, map[string]string{"session_id": sessionID}, "Started a new chat: %s\n", p.paint("cyan", sessionID))
	return nil
}

func historyCommand(st *state.State, f flags, p painter, log func(string, string)) error {
	limit, err := f.intInRange("limit", 1, maxHistoryLimit, defaultHistoryLimit)
	if err != nil {
		return err
	}
	return withConnection(st, f, log, func(_ *hatch.Client, service *chat.Service) error {
		events, err := service.History(f.value("session"), limit)
		if err != nil {
			return err
		}
		if !f.has("json") {
			printEvents(events, p)
			return nil
		}
		public := make([]map[string]string, 0, len(events))
		for _, event := range events {
			public = append(public, map[string]string{"id": event.ID, "role": event.Role, "text": event.Text})
		}
		printJSON(public)
		return nil
	})
}

func defaultCommand(st *state.State, f flags, p painter, log func(string, string)) error {
	if !st.LoggedIn() {
		// Never read browser cookies implicitly. The sign-in menu (or the
		// explicit --browser flag) asks before touching a browser profile.
		if err := loginCommand(st, f, nil, p, log); err != nil {
			return err
		}
		loaded, err := state.Load()
		if err != nil {
			return err
		}
		*st = loaded
	}
	if st.ViewerID == "" && st.Cookies[sessionCookie] != "" {
		client, err := newProxyHTTPClient(st.Cookies, st.AccessToken, f.cfg.Proxy)
		if err != nil {
			return err
		}
		if viewer := auth.FetchViewerID(client); viewer != "" {
			st.ViewerID = viewer
			_ = state.Save(st)
		}
	}
	_, _ = accounts.EnsureActive(f.value("label"))
	return withConnection(st, f, log, func(_ *hatch.Client, service *chat.Service) error {
		service.EnsureSession(false, "")
		if err := state.Save(st); err != nil {
			return err
		}
		return repl(st, f, service, p)
	})
}

func chatCommand(st *state.State, f flags, rest []string, p painter, log func(string, string)) error {
	sessionArg, err := continueSession(st, f)
	if err != nil {
		return err
	}
	prompt, err := chatPrompt(f, rest, os.Stdin, isTTY(os.Stdin))
	if err != nil {
		return err
	}
	return withConnection(st, f, log, func(_ *hatch.Client, service *chat.Service) error {
		if prompt == "" {
			service.EnsureSession(f.has("new"), sessionArg)
			if err := state.Save(st); err != nil {
				return err
			}
			return repl(st, f, service, p)
		}
		if !f.has("json") && !wantRaw(f) {
			return askLive(service, f, sessionArg, prompt, p)
		}
		text, messageID, sessionID, err := service.Send(prompt, sessionArg, f.has("new"))
		if err != nil {
			return err
		}
		reply := strings.TrimSpace(textutil.Safe(text))
		switch {
		case f.has("json"):
			printJSON(map[string]string{"text": text, "message_id": messageID, "session_id": sessionID})
		case wantRaw(f):
			_, _ = fmt.Fprintln(os.Stdout, reply)
		default:
			_, _ = fmt.Fprintf(os.Stdout, "%s: %s\n", p.paint("cyan", "muse"), reply)
		}
		return nil
	})
}

// askLive sends a one-shot prompt from a terminal and prints the reply as it
// grows, with a spinner on stderr until the first words arrive. Ctrl-C
// cancels the wait and exits with the interrupted code.
func askLive(service *chat.Service, f flags, sessionArg, prompt string, p painter) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	live := newLiveReply(os.Stdout, os.Stderr, p.paint("cyan", "muse")+": ", isTTY(os.Stderr) && !f.has("verbose"))
	if p.enabled {
		profile, light := tui.DetectProfile(), tui.LightBackgroundHint()
		live.render = func(text string, width int) string {
			return tui.RenderMarkdown(text, width, true, profile, light)
		}
		live.size = func() (int, int) {
			width, height, err := term.GetSize(int(os.Stdout.Fd()))
			if err != nil {
				return 0, 0
			}
			return width, height
		}
	}
	live.startSpinner()
	text, _, _, err := service.SendStream(ctx, prompt, sessionArg, f.has("new"), live.partial)
	if err != nil {
		live.abort()
		return err
	}
	live.finish(text)
	return nil
}

// wantRaw reports whether replies print bare: asked for with --raw, or implied
// by stdout being a pipe or file.
func wantRaw(f flags) bool {
	return f.has("raw") || !isTTY(os.Stdout)
}

func accountCommand(st *state.State, f flags, rest []string, p painter, log func(string, string)) error {
	command := "list"
	if len(rest) > 0 {
		command = rest[0]
	}
	switch command {
	case "list":
		return accountListCommand(st, f, p)
	case "current":
		return accountCurrentCommand(st, f, p)
	case "add":
		if st.LoggedIn() {
			_, _ = accounts.EnsureActive("")
		}
		return loginCommand(st, f, nil, p, log)
	case "switch":
		if len(rest) < 2 {
			return usagef("usage: musechat account switch <number|id|label>")
		}
		info, err := accounts.Switch(rest[1])
		if err != nil {
			return err
		}
		printResult(f, info, "%s Switched to %s.\n", p.paint("green", "✓"), textutil.SingleLine(info.Label))
		return nil
	case "remove", "delete":
		if len(rest) < 2 {
			return usagef("usage: musechat account remove <number|id|label>")
		}
		return accountRemoveCommand(f, rest[1])
	default:
		return usagef("unknown account command %q", command)
	}
}

func accountListCommand(st *state.State, f flags, p painter) error {
	if st.LoggedIn() {
		_, _ = accounts.EnsureActive("")
	}
	list, err := accounts.List()
	if err != nil {
		return err
	}
	if f.has("json") {
		printJSON(list)
		return nil
	}
	if len(list) == 0 {
		_, _ = fmt.Fprintln(os.Stdout, "No saved accounts. Run `musechat account add`.")
		return nil
	}
	for index, info := range list {
		mark := " "
		if info.Current {
			mark = p.paint("green", "*")
		}
		_, _ = fmt.Fprintf(os.Stdout, "%s %d. %s  %s\n", mark, index+1, textutil.SingleLine(info.Label), p.paint("dim", textutil.SingleLine(info.ID)))
	}
	return nil
}

func accountCurrentCommand(st *state.State, f flags, p painter) error {
	if !st.LoggedIn() {
		printResult(f, map[string]any{"logged_in": false}, "No active account.\n")
		return nil
	}
	info, err := accounts.EnsureActive("")
	if err != nil {
		return err
	}
	printResult(f, info, "%s  %s\n", textutil.SingleLine(info.Label), p.paint("dim", textutil.SingleLine(info.ID)))
	return nil
}

func accountRemoveCommand(f flags, target string) error {
	info, wasCurrent, err := accounts.Remove(target)
	if err != nil {
		return err
	}
	label := textutil.SingleLine(info.Label)
	message := "Removed " + label + ".\n"
	if wasCurrent {
		message = "Removed " + label + ". Active session was removed.\n"
	}
	printResult(f, map[string]any{"removed": info, "active_removed": wasCurrent}, "%s", message)
	return nil
}

func logoutCommand(f flags, p painter) error {
	if err := accounts.Logout(); err != nil {
		return err
	}
	printResult(f, map[string]any{"logged_in": false},
		"%s Local session ended. Saved accounts remain; run `musechat account switch <n>` or `musechat login`.\n", p.paint("green", "✓"))
	return nil
}
