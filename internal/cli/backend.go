package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"

	"github.com/Furtsy/musechat/internal/accounts"
	"github.com/Furtsy/musechat/internal/chat"
	"github.com/Furtsy/musechat/internal/state"
	"github.com/Furtsy/musechat/internal/textutil"
	"github.com/Furtsy/musechat/internal/tui"
)

// serviceBackend adapts chat.Service and the account store to tui.Backend.
// The start-up chat and history loads run in the background and can overlap a
// first message, so calls that use the shared connection and state take mu.
type serviceBackend struct {
	st      *state.State
	service *chat.Service
	mu      sync.Mutex
}

func (b *serviceBackend) AccountLabel() string { return accountLabel(b.st) }

func (b *serviceBackend) Current() tui.ChatInfo {
	info := tui.ChatInfo{ID: b.st.CurrentSession, Title: currentChatTitle(b.st)}
	for _, session := range b.st.Sessions {
		if session.SessionID == b.st.CurrentSession {
			info.Updated = parseTime(session.UpdatedAt)
		}
	}
	return info
}

func (b *serviceBackend) Chats() ([]tui.ChatInfo, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	sessions, err := b.service.ListSessions()
	if err != nil {
		return nil, err
	}
	out := make([]tui.ChatInfo, 0, len(sessions))
	for _, s := range sessions {
		if slices.Contains(b.st.DeletedSessions, s.SessionID) {
			continue
		}
		out = append(out, tui.ChatInfo{ID: s.SessionID, Title: cmp.Or(s.Title, "Untitled"), Updated: parseTime(s.UpdatedAt)})
	}
	return out, nil
}

func (b *serviceBackend) Open(target string) (tui.ChatInfo, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	chosen, err := b.service.Open(target)
	if err != nil {
		return tui.ChatInfo{}, err
	}
	_ = state.Save(b.st)
	return tui.ChatInfo{ID: chosen.SessionID, Title: cmp.Or(chosen.Title, "Untitled"), Updated: parseTime(chosen.UpdatedAt)}, nil
}

func (b *serviceBackend) History() ([]tui.Message, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	events, err := b.service.History("", defaultHistoryLimit)
	if err != nil {
		return nil, err
	}
	return messagesFromEvents(events), nil
}

// ExportChat saves the open chat to the default export folder.
func (b *serviceBackend) ExportChat() (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.st.CurrentSession == "" {
		return "", errors.New("there is no open chat to export")
	}
	var files []exportedFile
	var err error
	withSideSession(b.st, func() {
		files, err = runExport(b.service, exportOptions{
			dir:      defaultExportDir,
			format:   "md",
			session:  b.st.CurrentSession,
			progress: io.Discard,
		})
	})
	if err != nil {
		return "", err
	}
	if len(files) == 0 {
		return "", errors.New("the open chat is empty")
	}
	return files[0].Path, nil
}

// messagesFromEvents keeps the user and assistant turns of a history.
func messagesFromEvents(events []chat.Event) []tui.Message {
	var out []tui.Message
	for _, event := range events {
		text := strings.TrimSpace(event.Text)
		if text == "" {
			continue
		}
		role := tui.RoleMuse
		switch event.Role {
		case "assistant":
		case "user":
			role = tui.RoleUser
		default:
			continue
		}
		out = append(out, tui.Message{Role: role, Text: text, At: event.Time()})
	}
	return out
}

func (b *serviceBackend) NewChat() tui.ChatInfo {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.service.EnsureSession(true, "")
	_ = state.Save(b.st)
	return tui.ChatInfo{ID: b.st.CurrentSession, Title: currentChatTitle(b.st)}
}

func (b *serviceBackend) Send(ctx context.Context, text string, onPartial func(string)) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	reply, _, _, err := b.service.SendStream(ctx, text, b.st.CurrentSession, false, onPartial)
	_ = state.Save(b.st)
	return reply, err
}

func (b *serviceBackend) Command(name string, args []string) tui.Outcome {
	switch name {
	case "status":
		return tui.Outcome{Lines: []string{
			"VM " + cmp.Or(b.st.VMID, "?"),
			"session " + cmp.Or(b.st.CurrentSession, "?"),
			"cwd " + currentDir(),
		}}
	case "account", "accounts":
		return b.accountOutcome(args)
	case "rename":
		return b.renameOutcome(args)
	case "pin", "unpin", "archive", "unarchive":
		return b.chatSessionOutcome(name, args)
	case "delete":
		return b.deleteChatOutcome(args)
	case "search":
		return b.searchChatsOutcome(args)
	}
	return tui.Outcome{Err: fmt.Errorf("unknown command %q", name)}
}

// safeChatErr keeps server error text on one safe line.
func safeChatErr(err error) error {
	if err == nil {
		return nil
	}
	return errors.New(textutil.SingleLine(err.Error()))
}

func (b *serviceBackend) renameOutcome(args []string) tui.Outcome {
	title := textutil.SingleLine(strings.Join(args, " "))
	if title == "" {
		return tui.Outcome{Err: errors.New(tui.UsageRename)}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	sessionID := strings.TrimSpace(b.st.CurrentSession)
	if sessionID == "" {
		return tui.Outcome{Err: errors.New("there is no open chat to rename")}
	}
	if err := b.service.RenameSession(sessionID, title); err != nil {
		return tui.Outcome{Err: safeChatErr(err)}
	}
	_ = state.Save(b.st)
	return tui.Outcome{
		Lines:        []string{"Renamed chat to " + title + "."},
		StateChanged: true,
		Refresh:      true,
	}
}

func (b *serviceBackend) chatSessionOutcome(name string, args []string) tui.Outcome {
	if len(args) > 0 {
		return tui.Outcome{Err: fmt.Errorf("usage: /%s", name)}
	}
	var past string
	var action func(*chat.Service, string) error
	switch name {
	case "pin":
		past, action = "Pinned", func(s *chat.Service, id string) error { return s.PinSession(id) }
	case "unpin":
		past, action = "Unpinned", func(s *chat.Service, id string) error { return s.UnpinSession(id) }
	case "archive":
		past, action = "Archived", func(s *chat.Service, id string) error { return s.ArchiveSession(id) }
	case "unarchive":
		past, action = "Unarchived", func(s *chat.Service, id string) error { return s.UnarchiveSession(id) }
	default:
		return tui.Outcome{Err: fmt.Errorf("unknown command %q", name)}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	sessionID := strings.TrimSpace(b.st.CurrentSession)
	if sessionID == "" {
		return tui.Outcome{Err: fmt.Errorf("there is no open chat to %s", name)}
	}
	if err := action(b.service, sessionID); err != nil {
		return tui.Outcome{Err: safeChatErr(err)}
	}
	_ = state.Save(b.st)
	return tui.Outcome{
		Lines:        []string{past + " chat " + textutil.SingleLine(sessionID) + "."},
		StateChanged: true,
		Refresh:      true,
	}
}

func (b *serviceBackend) deleteChatOutcome(args []string) tui.Outcome {
	if len(args) != 1 || args[0] != "--yes" {
		return tui.Outcome{Err: errors.New(tui.UsageDelete)}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	sessionID := strings.TrimSpace(b.st.CurrentSession)
	if sessionID == "" {
		return tui.Outcome{Err: errors.New("there is no open chat to delete")}
	}
	if err := b.service.DeleteSession(sessionID); err != nil {
		return tui.Outcome{Err: safeChatErr(err)}
	}
	// DeleteSession clears the current chat; start a fresh one and save it.
	b.st.CurrentSessionCleared = false
	b.service.EnsureSession(true, "")
	_ = state.Save(b.st)
	return tui.Outcome{
		Lines:        []string{"Deleted chat " + textutil.SingleLine(sessionID) + ". Started a new chat."},
		StateChanged: true,
		Refresh:      true,
	}
}

const (
	maxSearchHitTitle   = 60
	maxSearchHitSnippet = 120
	maxSearchHitLine    = 200
)

func (b *serviceBackend) searchChatsOutcome(args []string) tui.Outcome {
	query := textutil.SingleLine(strings.Join(args, " "))
	if query == "" {
		return tui.Outcome{Err: errors.New(tui.UsageSearch)}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	result, err := b.service.SearchChats(query, defaultSearchLimit, "")
	if err != nil {
		return tui.Outcome{Err: safeChatErr(err)}
	}
	if len(result.Hits) == 0 {
		return tui.Outcome{Lines: []string{"No matches for " + query + "."}}
	}
	lines := make([]string, 0, len(result.Hits)+2)
	lines = append(lines, "Search results for "+query+":")
	for i, hit := range result.Hits {
		lines = append(lines, fmt.Sprintf("%d. %s", i+1, searchHitLine(hit)))
	}
	if result.HasMore {
		lines = append(lines, "More matches exist; narrow the query.")
	}
	return tui.Outcome{Lines: lines}
}

func searchHitLine(hit chat.SearchHit) string {
	title := clipChatText(hit.Title, maxSearchHitTitle)
	id := textutil.SingleLine(hit.SessionID)
	label := title
	switch {
	case label != "" && id != "" && label != id:
		label += " (" + id + ")"
	case label == "" && id != "":
		label = id
	case label == "":
		label = "(unknown chat)"
	}
	if snippet := clipChatText(cmp.Or(hit.Snippet, hit.Text), maxSearchHitSnippet); snippet != "" {
		label += ": " + snippet
	}
	return clipChatText(label, maxSearchHitLine)
}

func clipChatText(text string, limit int) string {
	text = textutil.SingleLine(text)
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	if limit <= 1 {
		return string(runes[:limit])
	}
	return string(runes[:limit-1]) + "…"
}

func (b *serviceBackend) accountList() ([]string, error) {
	_, _ = accounts.EnsureActive("")
	list, err := accounts.List()
	if err != nil {
		return nil, err
	}
	var lines []string
	for index, info := range list {
		mark := " "
		if info.Current {
			mark = "*"
		}
		lines = append(lines, fmt.Sprintf("%s %d. %s", mark, index+1, textutil.SingleLine(info.Label)))
	}
	if len(lines) == 0 {
		return []string{"No saved accounts. Use /account add."}, nil
	}
	return append(lines,
		"",
		"/account add        sign in and save another account",
		"/account switch <n> switch account",
		"/account remove <n> remove account",
	), nil
}

// accountUsage is a usage error followed by the saved accounts.
func (b *serviceBackend) accountUsage(usage string) tui.Outcome {
	out := tui.Outcome{Err: errors.New(usage)}
	if lines, err := b.accountList(); err == nil {
		out.Lines = lines
	}
	return out
}

func (b *serviceBackend) accountOutcome(args []string) tui.Outcome {
	command := "list"
	if len(args) > 0 {
		command = args[0]
	}
	switch command {
	case "list":
		lines, err := b.accountList()
		return tui.Outcome{Lines: lines, Err: err}
	case "add":
		executable, err := os.Executable()
		if err != nil {
			return tui.Outcome{Err: err}
		}
		return tui.Outcome{
			Exec:    exec.Command(executable, "account", "add"),
			Message: "Account add complete. Restart `musechat` to use the new session.",
		}
	case "switch", "use":
		return b.accountSwitch(args)
	case "remove", "delete":
		return b.accountRemove(args)
	case "current":
		return b.accountCurrent()
	}
	return tui.Outcome{Err: fmt.Errorf("unknown account command %q", command)}
}

func (b *serviceBackend) accountSwitch(args []string) tui.Outcome {
	if len(args) < 2 {
		return b.accountUsage("usage: /account switch <n|id|label>")
	}
	info, err := accounts.Switch(args[1])
	if err != nil {
		return tui.Outcome{Err: err}
	}
	return tui.Outcome{Quit: true, StateChanged: true, Message: "Switched to " + textutil.SingleLine(info.Label) + ". Restart `musechat` to use it."}
}

func (b *serviceBackend) accountRemove(args []string) tui.Outcome {
	if len(args) < 2 {
		return b.accountUsage("usage: /account remove <n|id|label>")
	}
	info, wasCurrent, err := accounts.Remove(args[1])
	if err != nil {
		return tui.Outcome{Err: err}
	}
	if wasCurrent {
		return tui.Outcome{Quit: true, StateChanged: true, Message: "Removed " + textutil.SingleLine(info.Label) + ". Restart `musechat` to use the remaining session."}
	}
	return tui.Outcome{Lines: []string{"Removed " + textutil.SingleLine(info.Label)}}
}

func (b *serviceBackend) accountCurrent() tui.Outcome {
	if !b.st.LoggedIn() {
		return tui.Outcome{Lines: []string{"No active account."}}
	}
	info, err := accounts.EnsureActive("")
	if err != nil {
		return tui.Outcome{Err: err}
	}
	return tui.Outcome{Lines: []string{textutil.SingleLine(info.Label)}}
}

func currentDir() string {
	dir, err := os.Getwd()
	if err != nil {
		return "."
	}
	return textutil.Safe(dir)
}

func accountLabel(st *state.State) string {
	if st.AccountName != "" {
		return st.AccountName
	}
	if st.ViewerID != "" {
		return "Muse " + shortAccount(st.ViewerID)
	}
	// The browser-cookie flow does not expose a display name. "Muse" is the
	// avatar name, which is friendlier than a raw hostname.
	return "Muse"
}

func shortAccount(value string) string {
	if len(value) <= 8 {
		return value
	}
	return value[:8]
}

func currentChatTitle(st *state.State) string {
	if st.CurrentSession == "" {
		return "New chat"
	}
	for _, session := range st.Sessions {
		if session.SessionID == st.CurrentSession && session.Title != "" {
			return session.Title
		}
	}
	return "New chat"
}
