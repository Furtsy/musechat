package cli

import (
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/Furtsy/musechat/internal/id"
	"github.com/Furtsy/musechat/internal/state"
	"github.com/Furtsy/musechat/internal/textutil"
)

// completeChatsCommand backs shell completion: it prints "id<TAB>title" for
// each locally tracked chat. It reads only the local state file (no network,
// no prompts) so it returns at once, and it stays silent when anything fails.
// bash expands the printed ids as shell words, so unsafe ids are left out.
func completeChatsCommand() error {
	st, err := state.Load()
	if err != nil {
		return nil
	}
	for _, session := range st.Sessions {
		if !id.Safe(session.SessionID) || slices.Contains(st.DeletedSessions, session.SessionID) {
			continue
		}
		_, _ = fmt.Fprintf(os.Stdout, "%s\t%s\n", session.SessionID, textutil.SingleLine(session.Title))
	}
	return nil
}

// continueSession resolves --continue/-c/--last to the most recently used
// chat id. It returns the --session value unchanged when neither is given.
func continueSession(st *state.State, f flags) (string, error) {
	if !f.has("continue") && !f.has("last") {
		return f.value("session"), nil
	}
	if f.has("new") {
		return "", usagef("--continue/--last cannot be combined with --new")
	}
	if f.value("session") != "" {
		return "", usagef("--continue/--last cannot be combined with --session")
	}
	return latestSession(st)
}

// latestSession picks the chat with the newest local UpdatedAt, falling back
// to the current chat. Locally deleted (tombstoned) chats are skipped; the
// state records no archived flag, so archived chats cannot be told apart.
func latestSession(st *state.State) (string, error) {
	best, bestTime := "", time.Time{}
	for _, session := range st.Sessions {
		if session.SessionID == "" || slices.Contains(st.DeletedSessions, session.SessionID) {
			continue
		}
		updated, err := time.Parse(time.RFC3339Nano, session.UpdatedAt)
		if best == "" || (err == nil && updated.After(bestTime)) {
			best, bestTime = session.SessionID, updated
		}
	}
	if best == "" && !slices.Contains(st.DeletedSessions, st.CurrentSession) {
		best = st.CurrentSession
	}
	if best == "" {
		return "", usagef("no previous chat to continue; start one with `musechat ask <prompt>`")
	}
	return best, nil
}
