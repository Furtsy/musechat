package chat

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestLineDecoderSplitsUTF8AndDropsOversize(t *testing.T) {
	line := `{"text":"İstanbul 😀 çğüşö"}`
	data := []byte(line + "\n" + "second\n")
	decoder := lineDecoder{max: 256}
	var lines [][]byte
	for _, chunk := range [][]byte{data[:5], data[5:9], data[9 : len(line)-4], data[len(line)-4 : len(line)+1], data[len(line)+1:]} {
		lines = append(lines, decoder.feed(chunk)...)
	}
	if len(lines) != 2 {
		t.Fatalf("lines = %d (%q), want 2", len(lines), lines)
	}
	if string(lines[0]) != line || !utf8.Valid(lines[0]) {
		t.Fatalf("first line = %q valid=%v", lines[0], utf8.Valid(lines[0]))
	}
	if string(lines[1]) != "second" {
		t.Fatalf("second line = %q", lines[1])
	}

	small := lineDecoder{max: 8}
	got := small.feed([]byte("0123456789"))
	if len(got) != 0 {
		t.Fatalf("oversized partial produced %q", got)
	}
	// The newline terminates and discards the oversized line; the next line survives.
	got = small.feed([]byte("more\nok\n"))
	if len(got) != 1 || string(got[0]) != "ok" {
		t.Fatalf("after oversized line = %q", got)
	}
}

func TestPartialSinkNeverRegressesOrRepeats(t *testing.T) {
	var seen []string
	sink := newPartialSink(func(text string) { seen = append(seen, text) })
	sink.Emit("")
	sink.Emit("   ")
	sink.Emit("  Hello \n")
	sink.Emit("Hello")
	sink.Emit("Hel")
	sink.Emit("\tHello world  ")
	sink.Emit("Hello")
	nilCallback := newPartialSink(nil)
	nilCallback.Emit("ignored") // must not panic or call anything
	if len(seen) != 2 || seen[0] != "Hello" || seen[1] != "Hello world" {
		t.Fatalf("seen = %q", seen)
	}
	if strings.HasPrefix("Hello", seen[0]) == false || strings.TrimSpace(seen[1]) != seen[1] || strings.TrimSpace(seen[0]) != seen[0] {
		t.Fatalf("emitted partials are not trimmed: %q", seen)
	}
}

func TestStreamHintBuffersFiltersAndReplacesFinal(t *testing.T) {
	var partials []string
	sink := newPartialSink(func(text string) { partials = append(partials, text) })
	hint := newStreamHint("session-1", sink)

	// Arrives before the ack: buffered, no partial yet.
	hint.feed([]byte(`{"type":"event","event":"delta.text_append","payload":{"session_id":"session-1","message_id":"assistant-msg-a1","reply_to_message_id":"assistant-msg-user-1","text":"Hel"}}` + "\n"))
	if len(partials) != 0 {
		t.Fatalf("partial emitted before ack: %q", partials)
	}
	hint.setAck("assistant-msg-user-1", "session-1")
	if len(partials) != 1 || partials[0] != "Hel" {
		t.Fatalf("after ack partials = %q", partials)
	}

	hint.feed([]byte(`{"event":"delta.text_append","payload":{"session_id":"other","message_id":"a1","reply_to_message_id":"user-1","text":"WRONG"}}` + "\n"))
	hint.feed([]byte(`{"event":"delta.text_append","payload":{"session_id":"session-1","message_id":"a1","reply_to_message_id":"user-2","text":"WRONG2"}}` + "\n"))
	hint.feed([]byte(`{"event":"delta.text_append","payload":{"session_id":"session-1","message_id":"assistant-msg-user-1","text":"echo"}}` + "\n"))
	if len(partials) != 1 {
		t.Fatalf("filtered events leaked partials: %q", partials)
	}

	// reply_to without the assistant-msg- prefix still matches the ack id.
	hint.feed([]byte(`{"event":"delta.text_append","payload":{"session_id":"session-1","message_id":"assistant-msg-a1","reply_to_message_id":"user-1","text":"lo"}}` + "\n"))
	if partials[len(partials)-1] != "Hello" {
		t.Fatalf("accumulated = %q, want Hello", partials)
	}

	// Final snapshot replaces accumulated text.
	hint.feed([]byte(`{"event":"delta.message_done","payload":{"session_id":"session-1","message_id":"assistant-msg-a1","display_text":"Hello final"}}` + "\n"))
	if partials[len(partials)-1] != "Hello final" {
		t.Fatalf("final snapshot = %q", partials)
	}
	if !hint.terminalState() {
		t.Fatal("message_done did not mark terminal")
	}

	hint.feed([]byte(`{"event":"message.assistant","payload":{"session_id":"session-1","transcript":{"display_text":"Transcript final"}}}` + "\n"))
	if partials[len(partials)-1] != "Transcript final" {
		t.Fatalf("transcript snapshot = %q", partials)
	}

	// task.status terminal variants only mark terminal after this turn has
	// produced an accepted assistant event.
	for _, status := range []string{"running", "completed", "failed", "errored", "cancelled", "canceled"} {
		h := newStreamHint("s", nil)
		h.setAck("u", "s")
		h.feed([]byte(`{"event":"task.status","payload":{"status":"` + status + `"}}` + "\n"))
		if h.terminalState() {
			t.Fatalf("status %q marked terminal before current-turn assistant activity", status)
		}
		h.feed([]byte(`{"event":"delta.text_append","payload":{"session_id":"s","message_id":"assistant-msg-a1","reply_to_message_id":"u","text":"x"}}` + "\n"))
		h.feed([]byte(`{"event":"task.status","payload":{"status":"` + status + `"}}` + "\n"))
		if got, want := h.terminalState(), isTerminalTaskStatus(status); got != want {
			t.Fatalf("status %q terminal = %v, want %v", status, got, want)
		}
	}
}

func TestStreamHintTerminalScopedToCurrentTurn(t *testing.T) {
	var partials []string
	sink := newPartialSink(func(text string) { partials = append(partials, text) })
	hint := newStreamHint("s", sink)
	hint.setAck("user-1", "s")

	// Unrelated trailing terminal events must not mark the turn terminal or
	// leak a previous reply.
	hint.feed([]byte(`{"event":"task.status","payload":{"session_id":"s","status":"completed"}}` + "\n"))
	hint.feed([]byte(`{"event":"delta.message_done","payload":{"session_id":"s","message_id":"assistant-msg-old","display_text":"old"}}` + "\n"))
	hint.feed([]byte(`{"event":"delta.message_done","payload":{"session_id":"s","message_id":"assistant-msg-old","reply_to_message_id":"user-old","display_text":"old"}}` + "\n"))
	if hint.terminalState() {
		t.Fatal("unrelated trailing terminal event marked current turn terminal")
	}
	if len(partials) != 0 {
		t.Fatalf("unrelated terminal events emitted partials: %q", partials)
	}

	// Current-turn delta, then unrelated task.status with a foreign reply_to.
	hint.feed([]byte(`{"event":"delta.text_append","payload":{"session_id":"s","message_id":"assistant-msg-a1","reply_to_message_id":"user-1","text":"Hi "}}` + "\n"))
	hint.feed([]byte(`{"event":"task.status","payload":{"session_id":"s","status":"completed","reply_to_message_id":"user-old"}}` + "\n"))
	if hint.terminalState() {
		t.Fatal("task.status for an older reply marked terminal")
	}

	// The matching done event for the accepted assistant message is genuine.
	hint.feed([]byte(`{"event":"delta.message_done","payload":{"session_id":"s","message_id":"assistant-msg-a1","display_text":"Hi final"}}` + "\n"))
	if !hint.terminalState() {
		t.Fatal("current-turn message_done did not mark terminal")
	}
	if partials[len(partials)-1] != "Hi final" {
		t.Fatalf("partials = %q", partials)
	}

	// A genuine done event identified by reply_to marks terminal even without
	// a prior delta.
	direct := newStreamHint("s", nil)
	direct.setAck("user-1", "s")
	direct.feed([]byte(`{"event":"delta.message_done","payload":{"session_id":"s","message_id":"assistant-msg-a2","reply_to_message_id":"user-1","display_text":"done"}}` + "\n"))
	if !direct.terminalState() {
		t.Fatal("direct reply_to message_done did not mark terminal")
	}

	// Buffered terminal events from an older turn must not mark terminal once
	// the ack arrives.
	buffered := newStreamHint("s", sink)
	buffered.feed([]byte(`{"event":"delta.message_done","payload":{"session_id":"s","message_id":"assistant-msg-old","reply_to_message_id":"user-old","display_text":"old"}}` + "\n"))
	buffered.feed([]byte(`{"event":"task.status","payload":{"session_id":"s","status":"completed"}}` + "\n"))
	buffered.setAck("user-1", "s")
	if buffered.terminalState() {
		t.Fatal("buffered pre-ack terminal events marked terminal")
	}
}

func TestStreamHintDesyncStopsEmission(t *testing.T) {
	var partials []string
	sink := newPartialSink(func(text string) { partials = append(partials, text) })
	hint := newStreamHint("s", sink)
	hint.setAck("u", "s")
	hint.feed([]byte(`{"event":"delta.text_append","payload":{"session_id":"s","message_id":"assistant-msg-a1","reply_to_message_id":"u","text":"Hel"}}` + "\n"))
	if len(partials) != 1 || partials[0] != "Hel" {
		t.Fatalf("partials before desync = %q", partials)
	}
	hint.desync()
	hint.feed([]byte(`{"event":"delta.text_append","payload":{"session_id":"s","message_id":"assistant-msg-a1","reply_to_message_id":"u","text":"lo"}}` + "\n"))
	hint.setAck("u", "s")
	if len(partials) != 1 {
		t.Fatalf("desynced hint emitted partials: %q", partials)
	}

	// The subscription chunk handoff overflow path marks the hint desynced.
	var overflowPartials []string
	overflowHint := newStreamHint("s", newPartialSink(func(text string) {
		overflowPartials = append(overflowPartials, text)
	}))
	overflowHint.setAck("u", "s")
	sub := &subscription{hint: overflowHint}
	chunks := make(chan []byte, 1)
	chunks <- []byte("occupied")
	sub.deliverChunk(chunks, []byte("overflow"))
	if !sub.desynced.Load() {
		t.Fatal("overflow did not mark subscription desynced")
	}
	overflowHint.feed([]byte(`{"event":"delta.text_append","payload":{"session_id":"s","message_id":"assistant-msg-a1","reply_to_message_id":"u","text":"should not emit"}}` + "\n"))
	if len(overflowPartials) != 0 {
		t.Fatalf("overflowed subscription emitted partials: %q", overflowPartials)
	}
}

func TestStreamHintBufferAndTextAreBounded(t *testing.T) {
	hint := newStreamHint("s", newPartialSink(func(string) {}))
	for i := 0; i < maxHintBufferEvents*3; i++ {
		hint.feed([]byte(`{"event":"delta.text_append","payload":{"session_id":"s","text":"x"}}` + "\n"))
	}
	hint.mu.Lock()
	if len(hint.buffered) > maxHintBufferEvents || hint.bufferedBytes > maxHintBufferBytes {
		t.Fatalf("buffer = %d events / %d bytes", len(hint.buffered), hint.bufferedBytes)
	}
	hint.mu.Unlock()
	hint.setAck("u", "s")

	var huge strings.Builder
	huge.WriteString(`{"event":"delta.text_append","payload":{"session_id":"s","text":"`)
	huge.WriteString(strings.Repeat("😀", maxHintTextBytes/2))
	huge.WriteString(`"}}` + "\n")
	hint.feed([]byte(huge.String()))
	hint.mu.Lock()
	accumulated := hint.accumulated
	hint.mu.Unlock()
	if len(accumulated) > maxHintTextBytes {
		t.Fatalf("accumulated %d bytes > %d", len(accumulated), maxHintTextBytes)
	}
	if !utf8.ValidString(accumulated) {
		t.Fatal("truncated accumulated text is not valid UTF-8")
	}
}

func TestNextPollWaitRampsAndHonoursBase(t *testing.T) {
	if got := nextPollWait(fastPollWait, defaultPollInterval); got != 400*time.Millisecond {
		t.Fatalf("ramp 1 = %s", got)
	}
	if got := nextPollWait(400*time.Millisecond, defaultPollInterval); got != 800*time.Millisecond {
		t.Fatalf("ramp 2 = %s", got)
	}
	if got := nextPollWait(800*time.Millisecond, defaultPollInterval); got != 800*time.Millisecond {
		t.Fatalf("cap = %s", got)
	}
	if got := nextPollWait(fastPollWait, 20*time.Millisecond); got != 20*time.Millisecond {
		t.Fatalf("small base = %s", got)
	}
}

func TestTruncateTitleUTF8Boundary(t *testing.T) {
	if got := truncateTitle("", maxTitleBytes); got != newChatTitle {
		t.Fatalf("empty title = %q", got)
	}
	exact := strings.Repeat("a", maxTitleBytes)
	if got := truncateTitle(exact, maxTitleBytes); got != exact {
		t.Fatalf("exact title changed: %q", got)
	}
	for _, title := range []string{
		strings.Repeat("ğ", 100),
		strings.Repeat("😀", 40),
		"Merhaba dünya " + strings.Repeat("şöğü ", 30),
	} {
		got := truncateTitle(title, maxTitleBytes)
		if len(got) > maxTitleBytes {
			t.Fatalf("len(%q) = %d > %d", got, len(got), maxTitleBytes)
		}
		if !utf8.ValidString(got) {
			t.Fatalf("invalid UTF-8 title: %q", got)
		}
		if !strings.HasSuffix(got, "…") {
			t.Fatalf("truncated title has no ellipsis: %q", got)
		}
		if strings.HasSuffix(strings.TrimSuffix(got, "…"), " ") {
			t.Fatalf("truncated title kept trailing space: %q", got)
		}
	}
	if got := truncateTitle("hello world", 4); len(got) > 4 || !utf8.ValidString(got) {
		t.Fatalf("tiny budget = %q", got)
	}
}

func TestAckSessionID(t *testing.T) {
	cases := []struct {
		ack  any
		want string
	}{
		{map[string]any{"session_id": "s1"}, "s1"},
		{map[string]any{"result": map[string]any{"session_id": "s2"}}, "s2"},
		{map[string]any{"payload": map[string]any{"session_id": "s3"}}, "s3"},
		{[]any{map[string]any{"message_id": "m"}, map[string]any{"session_id": "s4"}}, "s4"},
		{map[string]any{"message_id": "m"}, ""},
		{nil, ""},
	}
	for _, tc := range cases {
		if got := ackSessionID(tc.ack); got != tc.want {
			t.Fatalf("ackSessionID(%v) = %q, want %q", tc.ack, got, tc.want)
		}
	}
}
