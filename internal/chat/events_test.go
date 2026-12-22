package chat

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/Furtsy/musechat/internal/hatch"
)

func TestAsSliceAndAsString(t *testing.T) {
	list := []any{"a", 1}
	if got := asSlice(list); len(got) != 2 || got[0] != "a" {
		t.Fatalf("asSlice(list) = %#v", got)
	}
	if got := asSlice("not a list"); got != nil {
		t.Fatalf("asSlice(string) = %#v, want nil", got)
	}
	if got := asSlice(nil); got != nil {
		t.Fatalf("asSlice(nil) = %#v, want nil", got)
	}

	cases := []struct {
		value any
		want  string
	}{
		{nil, ""},
		{"text", "text"},
		{json.Number("12.5"), "12.5"},
		{float64(42), "42"},
		{float64(42.5), "42.5"},
		{int(7), "7"},
		{true, "true"},
	}
	for _, tc := range cases {
		if got := asString(tc.value); got != tc.want {
			t.Fatalf("asString(%#v) = %q, want %q", tc.value, got, tc.want)
		}
	}
}

func TestParseAck(t *testing.T) {
	if got := parseAck(nil); got != nil {
		t.Fatalf("parseAck(nil) = %#v, want nil", got)
	}

	payload := map[string]any{"message_id": "m1"}
	if got := parseAck(&hatch.Response{JSON: payload}); got == nil {
		t.Fatal("parseAck(JSON) = nil")
	}

	single := parseAck(&hatch.Response{Text: `{"message_id":"m1"}`})
	m, ok := single.(map[string]any)
	if !ok || m["message_id"] != "m1" {
		t.Fatalf("parseAck(single) = %#v", single)
	}

	multi := parseAck(&hatch.Response{Text: "{\"id\":1}\n\nnot json\n{\"id\":2}\n"})
	list, ok := multi.([]any)
	if !ok || len(list) != 2 {
		t.Fatalf("parseAck(multi) = %#v", multi)
	}

	if got := parseAck(&hatch.Response{Text: "\n  \n"}); got != nil {
		t.Fatalf("parseAck(empty) = %#v, want nil", got)
	}
}

func TestFindUserEvent(t *testing.T) {
	events := []Event{
		{ID: "u1", Role: roleUser, Text: "old"},
		{ID: "u2", Role: roleUser, Text: "new"},
	}
	if got := findUserEvent(events, "u2", "", userEventBaseline{}); got != 1 {
		t.Fatalf("ack id match = %d, want 1", got)
	}
	if got := findUserEvent(events, "missing", "new", userEventBaseline{}); got != -1 {
		t.Fatalf("missing ack id = %d, want -1", got)
	}
	baseline := userEventBaseline{known: true, counts: map[string]int{"id:u1": 1}}
	if got := findUserEvent(events, "", "  new ", baseline); got != 1 {
		t.Fatalf("prompt match = %d, want 1", got)
	}
	if got := findUserEvent(events, "", "  new ", userEventBaseline{known: true}); got != 1 {
		t.Fatalf("prompt match without old event = %d, want 1", got)
	}
	if got := findUserEvent(events, "", "  old ", baseline); got != -1 {
		t.Fatalf("old prompt matched baseline event: %d", got)
	}
	if got := findUserEvent(events, "", "  new ", userEventBaseline{}); got != -1 {
		t.Fatalf("prompt match without baseline = %d, want -1", got)
	}
	if got := findUserEvent(events, "", "", baseline); got != -1 {
		t.Fatalf("empty prompt = %d, want -1", got)
	}
}

func TestFindReply(t *testing.T) {
	raw := []any{
		map[string]any{"message_id": "u1", "role": roleUser, "text": "hello"},
		map[string]any{"message_id": "a1", "role": roleAssistant, "text": "hi"},
	}
	reply := findReply(raw, "u1", "hello", userEventBaseline{})
	if reply == nil || reply.ID != "a1" || reply.Text != "hi" {
		t.Fatalf("findReply = %#v", reply)
	}

	if got := findReply(raw, "missing", "hello", userEventBaseline{}); got != nil {
		t.Fatalf("findReply missing ack = %#v, want nil", got)
	}

	blank := []any{
		map[string]any{"message_id": "u1", "role": roleUser, "text": "hello"},
		map[string]any{"message_id": "a1", "role": roleAssistant, "text": "  "},
	}
	if got := findReply(blank, "u1", "hello", userEventBaseline{}); got != nil {
		t.Fatalf("findReply blank assistant = %#v, want nil", got)
	}

	baseline := captureUserEventBaseline(raw, "hello")
	if got := findReply(raw, "", "hello", baseline); got != nil {
		t.Fatalf("baseline exchange matched as new reply: %#v", got)
	}
	repeated := append(append([]any(nil), raw...),
		map[string]any{"message_id": "u2", "role": roleUser, "text": "hello"},
		map[string]any{"message_id": "a2", "role": roleAssistant, "text": "hi again"},
	)
	if got := findReply(repeated, "", "hello", baseline); got == nil || got.ID != "a2" {
		t.Fatalf("new repeated prompt reply = %#v", got)
	}
}

func TestEventTime(t *testing.T) {
	rfc := Event{Raw: map[string]any{"created_at": "2026-12-11T20:00:00Z"}}
	if got := rfc.Time(); !got.Equal(time.Date(2026, 12, 11, 20, 0, 0, 0, time.UTC)) {
		t.Fatalf("RFC3339 time = %s", got)
	}

	seconds := Event{Raw: map[string]any{"payload": map[string]any{"ts": float64(1700000000)}}}
	if got := seconds.Time(); !got.Equal(time.Unix(1700000000, 0).UTC()) {
		t.Fatalf("seconds time = %s", got)
	}

	millis := Event{Raw: map[string]any{"timestamp": float64(1700000000000)}}
	if got := millis.Time(); !got.Equal(time.UnixMilli(1700000000000).UTC()) {
		t.Fatalf("millis time = %s", got)
	}

	for _, value := range []any{nil, "not a time", float64(0), float64(-5), json.Number("1")} {
		event := Event{Raw: map[string]any{"time": value}}
		if got := event.Time(); !got.IsZero() {
			t.Fatalf("time(%#v) = %s, want zero", value, got)
		}
	}
}

func TestUnixTime(t *testing.T) {
	cases := []struct {
		value float64
		ok    bool
	}{
		{0, false},
		{-1, false},
		{1700000000, true},
		{1700000000000, true},
	}
	for _, tc := range cases {
		if _, ok := unixTime(tc.value); ok != tc.ok {
			t.Fatalf("unixTime(%v) ok = %v, want %v", tc.value, ok, tc.ok)
		}
	}
	if got, ok := unixTime(1700000000); !ok || !got.Equal(time.Unix(1700000000, 0).UTC()) {
		t.Fatalf("unixTime(seconds) = %s, %v", got, ok)
	}
	if got, ok := unixTime(1700000000000); !ok || !got.Equal(time.UnixMilli(1700000000000).UTC()) {
		t.Fatalf("unixTime(millis) = %s, %v", got, ok)
	}
}

func TestHistoryEvents(t *testing.T) {
	events := []any{map[string]any{"id": "e1"}}
	if got := HistoryEvents(map[string]any{"result": map[string]any{"chat_events": events}}); len(got) != 1 {
		t.Fatalf("result.chat_events = %#v", got)
	}
	if got := HistoryEvents(map[string]any{"events": events}); len(got) != 1 {
		t.Fatalf("root.events = %#v", got)
	}
	if got := HistoryEvents(nil); got != nil {
		t.Fatalf("nil = %#v, want nil", got)
	}
	if got := HistoryEvents(map[string]any{"events": "wrong"}); got != nil {
		t.Fatalf("wrong type = %#v, want nil", got)
	}
}
