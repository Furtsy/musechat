package chat

import (
	"cmp"
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Furtsy/musechat/internal/id"
	"github.com/Furtsy/musechat/internal/state"
)

const (
	maxLocalSessions = state.MaxSessions
	maxTitleBytes    = 80
	newChatTitle     = "New chat"
	untitledChat     = "Untitled"
)

// SessionInfo is a local or remote chat summary.
type SessionInfo struct {
	SessionID string `json:"session_id"`
	Title     string `json:"title"`
	UpdatedAt string `json:"updated_at,omitempty"`
	Source    string `json:"-"`
}

// EnsureSession selects or creates the active chat id.
func (s *Service) EnsureSession(newSession bool, sessionID string) string {
	if sessionID != "" {
		s.State.CurrentSession = sessionID
	}
	if newSession || s.State.CurrentSession == "" {
		s.State.CurrentSession = id.New()
	}
	return s.State.CurrentSession
}

// TouchSession records a chat locally without overwriting a server title.
func (s *Service) TouchSession(sessionID, title string) {
	if sessionID == "" {
		return
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	for index := range s.State.Sessions {
		session := &s.State.Sessions[index]
		if session.SessionID == sessionID {
			session.UpdatedAt = now
			if title != "" && session.Title == "" {
				session.Title = title
			}
			return
		}
	}
	displayTitle := truncateTitle(strings.Join(strings.Fields(title), " "), maxTitleBytes)
	s.State.Sessions = append([]state.Session{{
		SessionID: sessionID,
		Title:     displayTitle,
		UpdatedAt: now,
	}}, s.State.Sessions...)
	if len(s.State.Sessions) > maxLocalSessions {
		s.State.Sessions = s.State.Sessions[:maxLocalSessions]
	}
}

// truncateTitle shortens title to at most maxBytes without splitting a UTF-8
// rune, trimming trailing spaces before adding an ellipsis when it fits.
func truncateTitle(title string, maxBytes int) string {
	if title == "" {
		return newChatTitle
	}
	if maxBytes <= 0 {
		return ""
	}
	if len(title) <= maxBytes {
		return title
	}
	budget := maxBytes
	suffix := ""
	if maxBytes >= len("…")+1 {
		budget = maxBytes - len("…")
		suffix = "…"
	}
	cut := budget
	for cut > 0 && !utf8.RuneStart(title[cut]) {
		cut--
	}
	prefix := strings.TrimRight(title[:cut], " ")
	if prefix == "" {
		return suffix
	}
	return prefix + suffix
}

// ListSessions merges remote chats with locally tracked ones.
func (s *Service) ListSessions() ([]SessionInfo, error) {
	return s.ListSessionsContext(context.Background())
}

// ListSessionsContext is ListSessions with a caller-controlled cancellation
// context. A cancelled context is an error, not an empty remote list. Remote
// failures other than cancellation are only logged so local chats stay usable
// offline; mutation commands use ListSessionsStrict instead.
func (s *Service) ListSessionsContext(ctx context.Context) ([]SessionInfo, error) {
	remote, err := s.remoteSessions(ctx)
	if err != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return s.mergeSessionList(remote), nil
}

// ListSessionsStrict is ListSessions that fails when the server's chat list
// cannot be fetched, instead of silently falling back to local chats. Numeric
// and prefix targets for session mutations resolve against this list so they
// can never hit a stale or degraded local-only index.
func (s *Service) ListSessionsStrict() ([]SessionInfo, error) {
	return s.ListSessionsStrictContext(context.Background())
}

// ListSessionsStrictContext is ListSessionsStrict with cancellation support.
func (s *Service) ListSessionsStrictContext(ctx context.Context) ([]SessionInfo, error) {
	remote, err := s.remoteSessions(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("could not list remote chats: %w", err)
	}
	return s.mergeSessionList(remote), nil
}

func (s *Service) mergeSessionList(remote []any) []SessionInfo {
	byID := make(map[string]SessionInfo)
	for _, session := range s.State.Sessions {
		if session.SessionID != "" {
			byID[session.SessionID] = SessionInfo{SessionID: session.SessionID, Title: session.Title, UpdatedAt: session.UpdatedAt, Source: "local"}
		}
	}
	for _, item := range remote {
		value := asMap(item)
		sessionID := cmp.Or(asString(value["session_id"]), asString(value["id"]))
		if !id.Safe(sessionID) {
			continue
		}
		local := byID[sessionID]
		byID[sessionID] = SessionInfo{
			SessionID: sessionID,
			Title:     cmp.Or(asString(value["title"]), local.Title, untitledChat),
			UpdatedAt: cmp.Or(asString(value["updated_at"]), asString(value["updatedAt"]), local.UpdatedAt),
			Source:    "remote",
		}
	}
	sessions := make([]SessionInfo, 0, len(byID))
	for _, session := range byID {
		sessions = append(sessions, session)
	}
	// byID is a map, so ties (chats without a timestamp) need a stable key or
	// the numbers shown by `chats` would not match what `open N` picks.
	sort.Slice(sessions, func(i, j int) bool {
		a, b := timestamp(sessions[i].UpdatedAt), timestamp(sessions[j].UpdatedAt)
		if a != b {
			return a > b
		}
		return sessions[i].SessionID < sessions[j].SessionID
	})
	return sessions
}

// remoteSessions returns the server's chat list. A failure is only logged so
// locally tracked chats stay usable offline.
func (s *Service) remoteSessions(ctx context.Context) ([]any, error) {
	body, err := s.Client.JSONRequestContext(ctx, "GET", "/api/session/list", nil, 0)
	if err != nil {
		s.Log(fmt.Sprintf("Could not list remote sessions: %v", err), "verbose")
		return nil, err
	}
	root := asMap(body)
	if remote := asSlice(asMap(root["result"])["sessions"]); remote != nil {
		return remote, nil
	}
	return asSlice(root["sessions"]), nil
}

func (s *Service) chooseSession(chosen SessionInfo) {
	s.State.CurrentSession = chosen.SessionID
	s.TouchSession(chosen.SessionID, chosen.Title)
	if chosen.Title == "" {
		return
	}
	for index := range s.State.Sessions {
		if s.State.Sessions[index].SessionID == chosen.SessionID {
			s.State.Sessions[index].Title = chosen.Title
			break
		}
	}
}

// Open selects a chat by 1-based index or id.
func (s *Service) Open(target string) (SessionInfo, error) {
	sessions, err := s.ListSessions()
	if err != nil {
		return SessionInfo{}, err
	}
	if number, err := strconv.Atoi(target); err == nil && number > 0 && number <= len(sessions) {
		chosen := sessions[number-1]
		s.chooseSession(chosen)
		return chosen, nil
	}
	for _, session := range sessions {
		if session.SessionID == target {
			s.chooseSession(session)
			return session, nil
		}
	}
	return SessionInfo{}, fmt.Errorf("no chat found for %q", target)
}

func timestamp(value string) int64 {
	if value == "" {
		return 0
	}
	if parsed, err := time.Parse(time.RFC3339Nano, value); err == nil {
		return parsed.UnixNano()
	}
	if numeric, err := strconv.ParseInt(value, 10, 64); err == nil {
		return numeric
	}
	return 0
}
