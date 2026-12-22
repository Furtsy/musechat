package chat

import (
	"cmp"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Furtsy/musechat/internal/hatch"
)

const (
	roleAssistant = "assistant"
	roleUser      = "user"
)

var historyEventKeys = []string{"chat_events", "events"}

func asMap(value any) map[string]any {
	m, _ := value.(map[string]any)
	return m
}

func asSlice(value any) []any {
	list, _ := value.([]any)
	return list
}

func asString(value any) string {
	if value == nil {
		return ""
	}
	switch v := value.(type) {
	case string:
		return v
	case json.Number:
		return v.String()
	case float64:
		if v == float64(int64(v)) {
			return strconv.FormatInt(int64(v), 10)
		}
		return strconv.FormatFloat(v, 'f', -1, 64)
	default:
		return fmt.Sprint(v)
	}
}

// Event is a normalised chat history item.
type Event struct {
	ID   string
	Role string
	Name string
	Text string
	Raw  any
}

func pickText(event map[string]any) string {
	payload := asMap(event["payload"])
	delta := asMap(event["delta"])
	candidates := []any{
		event["display_text"],
		event["text"],
		payload["display_text"],
		payload["text"],
		payload["content"],
		asMap(payload["content"])["text"],
		delta["text"],
		delta["text_append"],
	}
	for _, candidate := range candidates {
		if text, ok := candidate.(string); ok && text != "" {
			return text
		}
	}
	return ""
}

// NormaliseEvent converts one of Muse's many event shapes into an Event.
func NormaliseEvent(value any) Event {
	event := asMap(value)
	if event == nil {
		return Event{}
	}
	payload := asMap(event["payload"])
	name := cmp.Or(asString(event["event_name"]), asString(event["event"]), asString(event["type"]))
	role := cmp.Or(asString(payload["role"]), asString(event["role"]))
	if role == "" && strings.Contains(name, roleAssistant) {
		role = roleAssistant
	}
	if role == "" && strings.Contains(name, roleUser) {
		role = roleUser
	}
	messageID := cmp.Or(asString(event["message_id"]), asString(payload["message_id"]), asString(event["id"]))
	return Event{ID: messageID, Role: role, Name: name, Text: pickText(event), Raw: value}
}

// HistoryEvents extracts the chat event array from a history payload.
func HistoryEvents(body any) []any {
	root := asMap(body)
	if root == nil {
		return nil
	}
	for _, container := range []map[string]any{asMap(root["result"]), root} {
		for _, key := range historyEventKeys {
			if events, ok := container[key].([]any); ok {
				return events
			}
		}
	}
	return nil
}

func normaliseAll(raw []any) []Event {
	events := make([]Event, 0, len(raw))
	for _, item := range raw {
		events = append(events, NormaliseEvent(item))
	}
	return events
}

// parseAck reads the /chat/stream acknowledgement, which is either one JSON
// document or newline-delimited JSON.
func parseAck(response *hatch.Response) any {
	if response == nil {
		return nil
	}
	if response.JSON != nil {
		return response.JSON
	}
	var parsed []any
	for _, line := range strings.Split(response.Text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var value any
		if json.Unmarshal([]byte(line), &value) == nil {
			parsed = append(parsed, value)
		}
	}
	switch len(parsed) {
	case 0:
		return nil
	case 1:
		return parsed[0]
	default:
		return parsed
	}
}

func ackMessageID(ack any) string {
	items, ok := ack.([]any)
	if !ok {
		items = []any{ack}
	}
	for _, item := range items {
		value := asMap(item)
		messageID := cmp.Or(
			asString(value["message_id"]),
			asString(value["id"]),
			asString(asMap(value["payload"])["message_id"]),
			asString(asMap(value["result"])["message_id"]),
			asString(asMap(value["event"])["message_id"]),
		)
		if messageID != "" {
			return messageID
		}
	}
	return ""
}

func ackSessionID(ack any) string {
	items, ok := ack.([]any)
	if !ok {
		items = []any{ack}
	}
	for _, item := range items {
		value := asMap(item)
		if value == nil {
			continue
		}
		sessionID := cmp.Or(
			asString(value["session_id"]),
			asString(asMap(value["payload"])["session_id"]),
			asString(asMap(value["result"])["session_id"]),
			asString(asMap(value["event"])["session_id"]),
		)
		if sessionID != "" {
			return sessionID
		}
	}
	return ""
}

// userEventBaseline records the matching user events that already existed
// before this turn's prompt was posted. When an acknowledgement does not name
// a message id, only a user event that is new relative to this baseline can be
// the current send; otherwise a repeated prompt could return the old exchange.
type userEventBaseline struct {
	known  bool
	counts map[string]int
}

func captureUserEventBaseline(raw []any, prompt string) userEventBaseline {
	baseline := userEventBaseline{known: true, counts: map[string]int{}}
	wanted := strings.TrimSpace(prompt)
	if wanted == "" {
		return baseline
	}
	for _, event := range normaliseAll(raw) {
		if event.Role == roleUser && strings.TrimSpace(event.Text) == wanted {
			baseline.counts[userEventKey(event)]++
		}
	}
	return baseline
}

func userEventKey(event Event) string {
	if event.ID != "" {
		return "id:" + event.ID
	}
	if timestamp := event.Time(); !timestamp.IsZero() {
		return "ts:" + strconv.FormatInt(timestamp.UnixNano(), 10)
	}
	return "text:" + strings.TrimSpace(event.Text)
}

func findReply(raw []any, ackID, prompt string, baseline userEventBaseline) *Event {
	events := normaliseAll(raw)
	userIndex := findUserEvent(events, ackID, prompt, baseline)
	if userIndex == -1 {
		return nil
	}
	end := len(events)
	for index := userIndex + 1; index < len(events); index++ {
		if events[index].Role == roleUser {
			end = index
			break
		}
	}
	for index := end - 1; index > userIndex; index-- {
		if events[index].Role == roleAssistant && strings.TrimSpace(events[index].Text) != "" {
			return &events[index]
		}
	}
	return nil
}

// findUserEvent locates the user event of the current send, or -1.
//
// An exact prompt match is not enough: if the new user event has not appeared
// yet, an older exchange with the same text could be mistaken for this reply.
// The acknowledgement message id identifies this send when present. When the
// acknowledgement omits it, the candidate must be a matching user event that
// was not already in the pre-send baseline.
func findUserEvent(events []Event, ackID, prompt string, baseline userEventBaseline) int {
	if ackID != "" {
		for index, event := range events {
			if event.ID == ackID {
				return index
			}
		}
		return -1
	}
	if prompt == "" || !baseline.known {
		return -1
	}
	wanted := strings.TrimSpace(prompt)
	remaining := make(map[string]int, len(baseline.counts))
	for key, count := range baseline.counts {
		remaining[key] = count
	}
	match := -1
	for index, event := range events {
		if event.Role != roleUser || strings.TrimSpace(event.Text) != wanted {
			continue
		}
		key := userEventKey(event)
		if remaining[key] > 0 {
			remaining[key]--
			continue
		}
		match = index
	}
	return match
}

// timeKeys are the fields Muse events may carry their creation time in.
var timeKeys = []string{"created_at", "createdAt", "timestamp", "time", "ts"}

// Time returns when the event happened, or the zero time when the event
// carries no recognisable timestamp (RFC 3339 or Unix seconds/milliseconds).
func (e Event) Time() time.Time {
	event := asMap(e.Raw)
	for _, container := range []map[string]any{event, asMap(event["payload"])} {
		for _, key := range timeKeys {
			if parsed, ok := parseEventTime(container[key]); ok {
				return parsed
			}
		}
	}
	return time.Time{}
}

func parseEventTime(value any) (time.Time, bool) {
	switch v := value.(type) {
	case string:
		for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
			if parsed, err := time.Parse(layout, v); err == nil {
				return parsed, true
			}
		}
	case float64:
		return unixTime(v)
	}
	return time.Time{}, false
}

// unixTime accepts seconds or milliseconds since the epoch.
func unixTime(v float64) (time.Time, bool) {
	const millisThreshold = 1e11
	if v <= 0 {
		return time.Time{}, false
	}
	if v >= millisThreshold {
		return time.UnixMilli(int64(v)).UTC(), true
	}
	return time.Unix(int64(v), 0).UTC(), true
}
