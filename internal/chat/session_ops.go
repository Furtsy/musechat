package chat

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/Furtsy/musechat/internal/textutil"
)

const (
	sessionRenamePath    = "/session/rename"
	sessionPinPath       = "/session/pin"
	sessionUnpinPath     = "/session/unpin"
	sessionArchivePath   = "/session/archive"
	sessionUnarchivePath = "/session/unarchive"
	sessionDeletePath    = "/session/delete"
	chatSearchPath       = "/chat/search"
)

// SearchHit is one remote chat search result.
type SearchHit struct {
	SessionID string `json:"session_id,omitempty"`
	Title     string `json:"title,omitempty"`
	MessageID string `json:"message_id,omitempty"`
	EventID   string `json:"event_id,omitempty"`
	Role      string `json:"role,omitempty"`
	Snippet   string `json:"snippet,omitempty"`
	Text      string `json:"text,omitempty"`
}

// SearchResult is the response of the remote chat search endpoint.
type SearchResult struct {
	Hits    []SearchHit `json:"hits"`
	HasMore bool        `json:"has_more"`
}

// Session operation protocol (the gateway routes are listed in
// internal/routes/routes.json; docs/PROTOCOL.md is not in this repository):
//   - session.rename POSTs flat {session_id, title} to /session/rename.
//   - session.pin/unpin/archive/unarchive/delete POST
//     {method: "/api/session/<op>", session_id} to /session/<op>.
//   - chat.search GETs /chat/search with query, limit and session_id query
//     parameters.
//
// RenameSession changes a remote chat's title and mirrors it locally.
func (s *Service) RenameSession(sessionID, title string) error {
	return s.RenameSessionContext(context.Background(), sessionID, title)
}

// RenameSessionContext is RenameSession with cancellation support.
func (s *Service) RenameSessionContext(ctx context.Context, sessionID, title string) error {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return errors.New("session id is required")
	}
	title = textutil.SingleLine(title)
	if title == "" {
		return errors.New("title is required")
	}
	body := map[string]any{"session_id": sessionID, "title": title}
	if _, err := s.sessionActionBody(ctx, sessionRenamePath, body); err != nil {
		return fmt.Errorf("rename chat: %w", err)
	}
	for index := range s.State.Sessions {
		if s.State.Sessions[index].SessionID == sessionID {
			s.State.Sessions[index].Title = title
			break
		}
	}
	return nil
}

// PinSession pins a remote chat.
func (s *Service) PinSession(sessionID string) error {
	return s.PinSessionContext(context.Background(), sessionID)
}

// PinSessionContext is PinSession with cancellation support.
func (s *Service) PinSessionContext(ctx context.Context, sessionID string) error {
	return s.sessionIDAction(ctx, "pin chat", sessionPinPath, sessionID)
}

// UnpinSession unpins a remote chat.
func (s *Service) UnpinSession(sessionID string) error {
	return s.UnpinSessionContext(context.Background(), sessionID)
}

// UnpinSessionContext is UnpinSession with cancellation support.
func (s *Service) UnpinSessionContext(ctx context.Context, sessionID string) error {
	return s.sessionIDAction(ctx, "unpin chat", sessionUnpinPath, sessionID)
}

// ArchiveSession archives a remote chat.
func (s *Service) ArchiveSession(sessionID string) error {
	return s.ArchiveSessionContext(context.Background(), sessionID)
}

// ArchiveSessionContext is ArchiveSession with cancellation support.
func (s *Service) ArchiveSessionContext(ctx context.Context, sessionID string) error {
	return s.sessionIDAction(ctx, "archive chat", sessionArchivePath, sessionID)
}

// UnarchiveSession unarchives a remote chat.
func (s *Service) UnarchiveSession(sessionID string) error {
	return s.UnarchiveSessionContext(context.Background(), sessionID)
}

// UnarchiveSessionContext is UnarchiveSession with cancellation support.
func (s *Service) UnarchiveSessionContext(ctx context.Context, sessionID string) error {
	return s.sessionIDAction(ctx, "unarchive chat", sessionUnarchivePath, sessionID)
}

// DeleteSession deletes a remote chat and drops it from local state.
func (s *Service) DeleteSession(sessionID string) error {
	return s.DeleteSessionContext(context.Background(), sessionID)
}

// DeleteSessionContext is DeleteSession with cancellation support.
func (s *Service) DeleteSessionContext(ctx context.Context, sessionID string) error {
	response, err := s.sessionIDActionBody(ctx, "delete chat", sessionDeletePath, sessionID)
	if err != nil {
		return err
	}
	if !responseConfirmed(response) {
		return errors.New("delete chat: server did not confirm deletion")
	}
	sessionID = strings.TrimSpace(sessionID)
	s.State.MarkSessionDeleted(sessionID)
	return nil
}

func (s *Service) sessionIDAction(ctx context.Context, label, path, sessionID string) error {
	_, err := s.sessionIDActionBody(ctx, label, path, sessionID)
	return err
}

func (s *Service) sessionIDActionBody(ctx context.Context, label, path, sessionID string) (any, error) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil, errors.New("session id is required")
	}
	// Session mutation routes other than rename expect the gateway method
	// path in the body as well as session_id (see internal/routes/routes.json
	// and session.start).
	body := map[string]any{"method": "/api" + path, "session_id": sessionID}
	response, err := s.sessionActionBody(ctx, path, body)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", label, err)
	}
	return response, nil
}

func (s *Service) sessionActionBody(ctx context.Context, path string, body map[string]any) (any, error) {
	response, err := s.Client.JSONRequestContext(ctx, "POST", path, body, 0)
	if err != nil {
		return nil, err
	}
	if err := responseError(path, response); err != nil {
		return nil, err
	}
	return response, nil
}

// responseConfirmed reports positive confirmation of a deletion. A bare 2xx
// with neither ok:true nor a non-error result is ambiguous and must not be
// treated as success.
func responseConfirmed(body any) bool {
	root := asMap(body)
	if root == nil {
		return false
	}
	for _, container := range []map[string]any{root, asMap(root["result"])} {
		if container == nil {
			continue
		}
		if ok, present := container["ok"].(bool); present {
			return ok
		}
	}
	errValue, hasErr := root["error"]
	if hasErr && errValue != nil && errValue != "" {
		return false
	}
	result, hasResult := root["result"]
	if !hasResult || result == nil {
		return false
	}
	if resultMap := asMap(result); resultMap != nil {
		if errValue, hasErr := resultMap["error"]; hasErr && errValue != nil && errValue != "" {
			return false
		}
	}
	return true
}

// responseError reports an explicit {"ok": false} API failure that arrived
// with a 2xx HTTP status.
func responseError(label string, body any) error {
	root := asMap(body)
	if root == nil {
		return nil
	}
	for _, container := range []map[string]any{root, asMap(root["result"])} {
		if container == nil {
			continue
		}
		if ok, present := container["ok"].(bool); present && !ok {
			detail := asString(container["error"])
			if errObj := asMap(container["error"]); errObj != nil {
				detail = cmp.Or(asString(errObj["message"]), asString(errObj["code"]))
			}
			if detail == "" {
				detail = "request failed"
			}
			return fmt.Errorf("%s failed: %s", label, detail)
		}
	}
	return nil
}

// SearchChats searches chat messages on the server.
func (s *Service) SearchChats(query string, limit int, sessionID string) (SearchResult, error) {
	return s.SearchChatsContext(context.Background(), query, limit, sessionID)
}

// SearchChatsContext is SearchChats with cancellation support.
func (s *Service) SearchChatsContext(ctx context.Context, query string, limit int, sessionID string) (SearchResult, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return SearchResult{}, errors.New("search query is required")
	}
	if limit < 0 {
		return SearchResult{}, errors.New("limit must not be negative")
	}
	path := searchPath(query, limit, sessionID)
	body, err := s.Client.JSONRequestContext(ctx, "GET", path, nil, 0)
	if err != nil {
		return SearchResult{}, err
	}
	if err := responseError(chatSearchPath, body); err != nil {
		return SearchResult{}, err
	}
	return parseSearchResult(body), nil
}

func searchPath(query string, limit int, sessionID string) string {
	path := chatSearchPath + "?query=" + url.QueryEscape(query)
	if limit > 0 {
		path += "&limit=" + strconv.Itoa(limit)
	}
	if sessionID = strings.TrimSpace(sessionID); sessionID != "" {
		path += "&session_id=" + url.QueryEscape(sessionID)
	}
	return path
}

func parseSearchResult(body any) SearchResult {
	result := SearchResult{Hits: []SearchHit{}}
	root := asMap(body)
	if root == nil {
		return result
	}
	container := root
	for _, candidate := range []map[string]any{asMap(root["result"]), asMap(root["data"])} {
		if candidate == nil {
			continue
		}
		if _, ok := candidate["hits"]; ok {
			container = candidate
			break
		}
	}
	if rawHits, ok := container["hits"].([]any); ok {
		for _, raw := range rawHits {
			value := asMap(raw)
			if value == nil {
				continue
			}
			event := asMap(value["chat_event"])
			if event == nil {
				event = asMap(value["event"])
			}
			payload := asMap(event["payload"])
			session := asMap(value["session"])
			if session == nil {
				session = asMap(value["chat"])
			}
			textEvent := event
			if textEvent == nil {
				textEvent = value
			}
			normalised := NormaliseEvent(textEvent)
			sessionID := cmp.Or(
				asString(value["session_id"]),
				asString(event["session_id"]),
				asString(payload["session_id"]),
				asString(session["session_id"]),
				asString(session["id"]),
			)
			hit := SearchHit{
				SessionID: sessionID,
				Title:     cmp.Or(asString(session["title"]), asString(value["title"]), asString(event["title"])),
				MessageID: cmp.Or(
					asString(value["message_id"]),
					asString(event["message_id"]),
					asString(payload["message_id"]),
					asString(event["id"]),
				),
				EventID: cmp.Or(asString(event["id"]), asString(value["event_id"])),
				// Search payloads encode the role beside the flat hit, inside
				// payload, or only implicitly through event_name (for example
				// message.assistant); fall back to NormaliseEvent for the last.
				Role:    cmp.Or(asString(value["role"]), asString(payload["role"]), asString(event["role"]), normalised.Role),
				Snippet: cmp.Or(asString(value["snippet"]), asString(value["text"])),
				Text:    pickText(textEvent),
			}
			result.Hits = append(result.Hits, hit)
		}
	}
	result.HasMore = searchBool(container["has_more"])
	return result
}

func searchBool(value any) bool {
	switch v := value.(type) {
	case bool:
		return v
	case string:
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "true", "1", "yes":
			return true
		}
	case float64:
		return v != 0
	case json.Number:
		number, err := v.Float64()
		return err == nil && number != 0
	}
	return false
}
