package cli

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/Furtsy/musechat/internal/chat"
	"github.com/Furtsy/musechat/internal/hatch"
	"github.com/Furtsy/musechat/internal/state"
	"github.com/Furtsy/musechat/internal/textutil"
)

// withSessionConnection is a test seam for commands that need a gateway
// connection. Production code always uses withConnection.
var withSessionConnection = withConnection

// commandStdinIsTTY is a test seam for destructive-command confirmation.
var commandStdinIsTTY = func() bool { return isTTY(os.Stdin) }

func renameCommand(st *state.State, f flags, rest []string, p painter, log func(string, string)) error {
	if len(rest) < 2 {
		return usagef("usage: musechat rename <number|session-id> <title...>")
	}
	title := textutil.SingleLine(strings.Join(rest[1:], " "))
	if title == "" {
		return usagef("usage: musechat rename <number|session-id> <title...>")
	}
	return withSessionConnection(st, f, log, func(_ *hatch.Client, service *chat.Service) error {
		sessionID, _, err := resolveSessionTarget(service, rest[0])
		if err != nil {
			return err
		}
		if err := service.RenameSession(sessionID, title); err != nil {
			return err
		}
		printResult(f, map[string]any{"ok": true, "session_id": sessionID, "title": title},
			"Renamed chat %s to %s.\n", p.paint("dim", textutil.Safe(sessionID)), p.paint("bold", textutil.SingleLine(title)))
		return nil
	})
}

func pinCommand(st *state.State, f flags, rest []string, p painter, log func(string, string)) error {
	return sessionIDCommand(st, f, rest, p, log, "pin", "Pinned", func(service *chat.Service, sessionID string) error {
		return service.PinSession(sessionID)
	})
}

func unpinCommand(st *state.State, f flags, rest []string, p painter, log func(string, string)) error {
	return sessionIDCommand(st, f, rest, p, log, "unpin", "Unpinned", func(service *chat.Service, sessionID string) error {
		return service.UnpinSession(sessionID)
	})
}

func archiveCommand(st *state.State, f flags, rest []string, p painter, log func(string, string)) error {
	return sessionIDCommand(st, f, rest, p, log, "archive", "Archived", func(service *chat.Service, sessionID string) error {
		return service.ArchiveSession(sessionID)
	})
}

func unarchiveCommand(st *state.State, f flags, rest []string, p painter, log func(string, string)) error {
	return sessionIDCommand(st, f, rest, p, log, "unarchive", "Unarchived", func(service *chat.Service, sessionID string) error {
		return service.UnarchiveSession(sessionID)
	})
}

func sessionIDCommand(st *state.State, f flags, rest []string, p painter, log func(string, string), name, past string, action func(*chat.Service, string) error) error {
	if len(rest) != 1 {
		return usagef("usage: musechat %s <number|session-id>", name)
	}
	return withSessionConnection(st, f, log, func(_ *hatch.Client, service *chat.Service) error {
		sessionID, _, err := resolveSessionTarget(service, rest[0])
		if err != nil {
			return err
		}
		if err := action(service, sessionID); err != nil {
			return err
		}
		printResult(f, map[string]any{"ok": true, "session_id": sessionID},
			"%s chat %s.\n", past, p.paint("dim", textutil.Safe(sessionID)))
		return nil
	})
}

func deleteCommand(st *state.State, f flags, rest []string, p painter, log func(string, string)) error {
	if len(rest) != 1 {
		return usagef("usage: musechat delete <number|session-id>")
	}
	if !f.has("yes") && (f.has("json") || !commandStdinIsTTY()) {
		return usagef("delete needs --yes when stdin is not a terminal or --json is used")
	}
	if f.has("yes") {
		if _, err := strconv.Atoi(strings.TrimSpace(rest[0])); err == nil {
			return usagef("delete --yes needs an exact session id, not a chat number")
		}
	}
	return withSessionConnection(st, f, log, func(_ *hatch.Client, service *chat.Service) error {
		sessionID, title, err := resolveSessionTarget(service, rest[0])
		if err != nil {
			return err
		}
		if !f.has("yes") {
			label := textutil.Safe(sessionID)
			if title != "" {
				label = textutil.SingleLine(title) + " (" + label + ")"
			}
			answer, _ := askLine(fmt.Sprintf("Delete chat %s? This cannot be undone. [y/N] ", label))
			if !deleteConfirmed(answer) {
				return errors.New("delete cancelled; nothing was deleted")
			}
		}
		if err := service.DeleteSession(sessionID); err != nil {
			return err
		}
		printResult(f, map[string]any{"ok": true, "session_id": sessionID},
			"Deleted chat %s.\n", p.paint("dim", textutil.Safe(sessionID)))
		return nil
	})
}

func deleteConfirmed(answer string) bool {
	switch strings.ToLower(strings.TrimSpace(answer)) {
	case "y", "yes":
		return true
	}
	return false
}

// resolveSessionTarget maps a 1-based chat number, exact id or unique id
// prefix to a session id, matching `musechat open`. Session mutations require
// a successful remote list; when an exact non-numeric target is not in the
// list (for example an archived chat for unarchive) a well-formed session id
// is passed through directly.
func resolveSessionTarget(service *chat.Service, target string) (sessionID, title string, err error) {
	target = strings.TrimSpace(target)
	if target == "" {
		return "", "", usagef("session id is required")
	}
	sessions, err := service.ListSessionsStrict()
	if err != nil {
		return "", "", err
	}
	if number, convErr := strconv.Atoi(target); convErr == nil {
		if number < 1 || number > len(sessions) {
			return "", "", fmt.Errorf("chat %s is out of range (1-%d)", target, len(sessions))
		}
		chosen := sessions[number-1]
		return chosen.SessionID, chosen.Title, nil
	}
	var prefixMatches []chat.SessionInfo
	for _, session := range sessions {
		if session.SessionID == target {
			return session.SessionID, session.Title, nil
		}
		if strings.HasPrefix(session.SessionID, target) {
			prefixMatches = append(prefixMatches, session)
		}
	}
	switch len(prefixMatches) {
	case 1:
		return prefixMatches[0].SessionID, prefixMatches[0].Title, nil
	case 0:
		if looksLikeSessionID(target) {
			return target, "", nil
		}
		return "", "", fmt.Errorf("no chat found for %q", target)
	default:
		return "", "", fmt.Errorf("session prefix %q is ambiguous; it matches %d chats", target, len(prefixMatches))
	}
}

// looksLikeSessionID reports whether target is a plausible opaque chat id
// (UUID or similar). Plain words are rejected so typo text never reaches the
// mutation API as a guessed id.
func looksLikeSessionID(target string) bool {
	if len(target) < 2 || len(target) > 128 {
		return false
	}
	hasDigitOrSeparator := false
	for _, r := range target {
		switch {
		case r >= '0' && r <= '9':
			hasDigitOrSeparator = true
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z':
		case r == '-' || r == '_':
			hasDigitOrSeparator = true
		default:
			return false
		}
	}
	return hasDigitOrSeparator
}

func remoteSearchCommand(f flags, rest []string, p painter, logFuncs ...func(string, string)) error {
	limit, err := f.intInRange("limit", 1, maxSearchLimit, defaultSearchLimit)
	if err != nil {
		return err
	}
	query := strings.TrimSpace(strings.Join(rest, " "))
	if query == "" {
		return usagef("usage: musechat search --remote <query>")
	}
	sessionID := strings.TrimSpace(cmp.Or(f.value("session"), f.value("chat")))
	st, err := state.Load()
	if err != nil {
		return err
	}
	log := func(string, string) {}
	if len(logFuncs) > 0 && logFuncs[0] != nil {
		log = logFuncs[0]
	}
	return withSessionConnection(&st, f, log, func(_ *hatch.Client, service *chat.Service) error {
		result, err := service.SearchChats(query, limit, sessionID)
		if err != nil {
			return err
		}
		printRemoteSearch(f, result, query, p)
		return nil
	})
}

func printRemoteSearch(f flags, result chat.SearchResult, query string, p painter) {
	if f.has("json") {
		if result.Hits == nil {
			result.Hits = []chat.SearchHit{}
		}
		printJSON(result)
		return
	}
	if len(result.Hits) == 0 {
		_, _ = fmt.Fprintf(os.Stdout, "No matches for %s.\n", textutil.SingleLine(query))
	} else {
		for _, hit := range result.Hits {
			label := textutil.SingleLine(cmp.Or(hit.Title, hit.SessionID))
			if label == "" {
				label = "(unknown chat)"
			}
			var meta []string
			if sessionID := textutil.SingleLine(hit.SessionID); sessionID != "" {
				meta = append(meta, sessionID)
			}
			if messageID := textutil.SingleLine(hit.MessageID); messageID != "" {
				meta = append(meta, messageID)
			}
			if role := textutil.SingleLine(hit.Role); role != "" {
				meta = append(meta, role)
			}
			if len(meta) > 0 {
				_, _ = fmt.Fprintf(os.Stdout, "%s %s\n", p.paint("bold", label), p.paint("dim", "("+strings.Join(meta, " ")+")"))
			} else {
				_, _ = fmt.Fprintf(os.Stdout, "%s\n", p.paint("bold", label))
			}
			if snippet := textutil.Safe(cmp.Or(hit.Snippet, hit.Text)); strings.TrimSpace(snippet) != "" {
				_, _ = fmt.Fprintf(os.Stdout, "  %s\n", snippet)
			}
		}
	}
	if result.HasMore {
		_, _ = fmt.Fprintln(os.Stdout, p.paint("dim", "(more matches available; raise --limit)"))
	}
}
