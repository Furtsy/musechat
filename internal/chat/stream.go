package chat

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"

	"github.com/Furtsy/musechat/internal/hatch"
)

const (
	// maxSubscribeLineBytes caps one buffered NDJSON line. Larger lines are
	// discarded instead of growing memory.
	maxSubscribeLineBytes = 1 << 20
	// maxHintTextBytes caps the accumulated partial reply text.
	maxHintTextBytes = 64 * 1024
	// Events received before the stream acknowledgement are buffered within
	// these bounds so early deltas are not lost when the ack is known.
	maxHintBufferEvents = 64
	maxHintBufferBytes  = 64 * 1024
	hintChunkBuffer     = 64
)

// partialSink serialises onPartial callbacks from polling and the subscription
// hint, and never emits empty, duplicate, or backwards-prefix text.
type partialSink struct {
	mu   sync.Mutex
	last string
	fn   func(string)
}

func newPartialSink(fn func(string)) *partialSink {
	return &partialSink{fn: fn}
}

func (p *partialSink) Emit(text string) {
	if p == nil || p.fn == nil {
		return
	}
	// Match the final reply, which pollReply trims. Trimming before the
	// duplicate/prefix checks also keeps a later trimmed update from being
	// rejected because an earlier emission carried leading/trailing space.
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if text == p.last {
		return
	}
	if p.last != "" && strings.HasPrefix(p.last, text) {
		return
	}
	p.last = text
	p.fn(text)
}

// lineDecoder splits a byte stream into newline-delimited lines. It tolerates
// chunks split mid-UTF-8 rune and mid-line; lines longer than max are dropped.
type lineDecoder struct {
	buf     []byte
	discard bool
	max     int
}

func (d *lineDecoder) feed(chunk []byte) [][]byte {
	if d.max <= 0 {
		d.max = maxSubscribeLineBytes
	}
	var lines [][]byte
	for len(chunk) > 0 {
		index := bytes.IndexByte(chunk, '\n')
		if index < 0 {
			d.appendPartial(chunk)
			return lines
		}
		part := chunk[:index]
		chunk = chunk[index+1:]
		if d.discard {
			d.discard = false
			d.buf = d.buf[:0]
			continue
		}
		if len(d.buf)+len(part) > d.max {
			d.buf = d.buf[:0]
			continue
		}
		d.buf = append(d.buf, part...)
		line := bytes.TrimSpace(d.buf)
		if len(line) > 0 {
			lines = append(lines, append([]byte(nil), line...))
		}
		d.buf = d.buf[:0]
	}
	return lines
}

func (d *lineDecoder) appendPartial(part []byte) {
	if d.discard {
		return
	}
	if len(d.buf)+len(part) > d.max {
		d.buf = d.buf[:0]
		d.discard = true
		return
	}
	d.buf = append(d.buf, part...)
}

// hintEvent is the subset of a /chat/subscribe frame the hint uses.
type hintEvent struct {
	name      string
	sessionID string
	messageID string
	replyTo   string
	text      string
	status    string
}

type bufferedHint struct {
	event hintEvent
	size  int
}

// streamHint applies subscribe frames in order. It is only a latency hint:
// polling /chat/history remains authoritative for the final reply.
type streamHint struct {
	mu            sync.Mutex
	decoder       lineDecoder
	sessionID     string
	ackID         string
	ackReady      bool
	buffered      []bufferedHint
	bufferedBytes int
	accumulated   string
	terminal      bool
	turnAccepted  bool
	assistantIDs  map[string]struct{}
	stopped       atomic.Bool
	emitMu        sync.Mutex
	sink          *partialSink
}

func newStreamHint(sessionID string, sink *partialSink) *streamHint {
	return &streamHint{
		decoder:   lineDecoder{max: maxSubscribeLineBytes},
		sessionID: sessionID,
		sink:      sink,
	}
}

func (h *streamHint) feed(chunk []byte) {
	if h.stopped.Load() {
		return
	}
	h.mu.Lock()
	if h.stopped.Load() {
		h.mu.Unlock()
		return
	}
	for _, line := range h.decoder.feed(chunk) {
		if event, ok := parseHintEvent(line); ok {
			h.applyLocked(event)
		}
	}
	candidate := h.accumulated
	h.mu.Unlock()
	h.emit(candidate)
}

func (h *streamHint) emit(candidate string) {
	if candidate == "" || h.sink == nil {
		return
	}
	h.emitMu.Lock()
	defer h.emitMu.Unlock()
	if h.stopped.Load() {
		return
	}
	h.sink.Emit(candidate)
}

func (h *streamHint) setAck(ackID, sessionID string) {
	h.mu.Lock()
	if h.stopped.Load() {
		h.mu.Unlock()
		return
	}
	if ackID != "" {
		h.ackID = ackID
	}
	if sessionID != "" {
		h.sessionID = sessionID
	}
	if h.ackReady {
		h.mu.Unlock()
		return
	}
	h.ackReady = true
	buffered := h.buffered
	h.buffered = nil
	h.bufferedBytes = 0
	for _, item := range buffered {
		h.applyReadyLocked(item.event, true)
	}
	candidate := h.accumulated
	h.mu.Unlock()
	h.emit(candidate)
}

func (h *streamHint) terminalState() bool {
	if h == nil {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.terminal
}

func (h *streamHint) stop() {
	h.stopped.Store(true)
}

// desync permanently disables the hint. It is used when the subscription's
// chunk handoff overflows: the remaining bytes belong to a stream whose NDJSON
// framing is now corrupted, so no further text may be emitted from it.
func (h *streamHint) desync() {
	h.stopped.Store(true)
	h.mu.Lock()
	h.buffered = nil
	h.bufferedBytes = 0
	h.mu.Unlock()
}

func (h *streamHint) applyLocked(event hintEvent) {
	if !h.ackReady {
		h.bufferEventLocked(event)
		return
	}
	h.applyReadyLocked(event, false)
}

func (h *streamHint) bufferEventLocked(event hintEvent) {
	size := hintEventSize(event)
	if size > maxHintBufferBytes {
		return
	}
	for len(h.buffered) >= maxHintBufferEvents || (h.bufferedBytes+size > maxHintBufferBytes && len(h.buffered) > 0) {
		h.bufferedBytes -= h.buffered[0].size
		h.buffered = h.buffered[1:]
	}
	if h.bufferedBytes+size > maxHintBufferBytes {
		return
	}
	h.buffered = append(h.buffered, bufferedHint{event: event, size: size})
	h.bufferedBytes += size
}

func hintEventSize(event hintEvent) int {
	return len(event.name) + len(event.sessionID) + len(event.messageID) + len(event.replyTo) + len(event.text) + len(event.status) + 16
}

func (h *streamHint) applyReadyLocked(event hintEvent, fromBuffer bool) {
	if event.sessionID != "" && h.sessionID != "" && event.sessionID != h.sessionID {
		return
	}
	switch event.name {
	case "task.status":
		// A task terminal is only evidence for the current turn after this
		// turn has produced an assistant delta/message, and it must not be an
		// unrelated pre-ack event that was sitting in the buffer. Events that
		// name a reply/message must match this turn.
		if isTerminalTaskStatus(event.status) && !fromBuffer && h.turnAccepted && h.matchesCurrentTurnLocked(event) {
			h.terminal = true
		}
	case "delta.text_append":
		if !h.acceptAssistantLocked(event) || event.text == "" {
			return
		}
		h.noteAssistantLocked(event)
		h.accumulated = capHintText(h.accumulated + event.text)
	case "delta.message_done":
		if !h.acceptAssistantLocked(event) || !h.matchesCurrentTurnLocked(event) {
			return
		}
		if fromBuffer && normalizeMessageID(event.replyTo) == "" {
			// A pre-ack terminal frame without reply_to cannot be attributed to
			// this turn; polling remains authoritative for the final text.
			return
		}
		h.noteAssistantLocked(event)
		h.terminal = true
		if event.text != "" {
			h.accumulated = capHintText(event.text)
		}
	case "message.assistant":
		if !h.acceptAssistantLocked(event) || !h.matchesCurrentTurnLocked(event) {
			return
		}
		if fromBuffer && normalizeMessageID(event.replyTo) == "" {
			return
		}
		h.noteAssistantLocked(event)
		if event.text != "" {
			h.accumulated = capHintText(event.text)
		}
	}
}

func (h *streamHint) noteAssistantLocked(event hintEvent) {
	h.turnAccepted = true
	if id := normalizeMessageID(event.messageID); id != "" {
		if h.assistantIDs == nil {
			h.assistantIDs = make(map[string]struct{})
		}
		h.assistantIDs[id] = struct{}{}
	}
}

// matchesCurrentTurnLocked reports whether an assistant or task event can be
// attributed to the turn identified by ackID. Explicit reply_to values must
// match the ack id; message ids must be one already accepted this turn (or the
// ack id itself, which is rejected as the user's own echo). Generic events
// without identifiers are only accepted after this turn has produced an
// assistant event.
func (h *streamHint) matchesCurrentTurnLocked(event hintEvent) bool {
	ackID := normalizeMessageID(h.ackID)
	if replyTo := normalizeMessageID(event.replyTo); replyTo != "" {
		return ackID != "" && replyTo == ackID
	}
	messageID := normalizeMessageID(event.messageID)
	if messageID != "" {
		if ackID != "" && messageID == ackID {
			return false
		}
		if _, ok := h.assistantIDs[messageID]; ok {
			return true
		}
		return ackID == "" && h.turnAccepted
	}
	return h.turnAccepted
}

// acceptAssistantLocked rejects frames for the user's own prompt and frames
// explicitly replying to a different user message once the ack id is known.
func (h *streamHint) acceptAssistantLocked(event hintEvent) bool {
	ackID := normalizeMessageID(h.ackID)
	messageID := normalizeMessageID(event.messageID)
	if ackID != "" && messageID != "" && messageID == ackID {
		return false
	}
	if replyTo := normalizeMessageID(event.replyTo); replyTo != "" {
		if ackID == "" || replyTo != ackID {
			return false
		}
	}
	return true
}

func normalizeMessageID(id string) string {
	return strings.TrimPrefix(strings.TrimSpace(id), "assistant-msg-")
}

func capHintText(text string) string {
	if len(text) <= maxHintTextBytes {
		return text
	}
	return truncateUTF8Bytes(text, maxHintTextBytes)
}

func truncateUTF8Bytes(text string, maxBytes int) string {
	if len(text) <= maxBytes {
		return text
	}
	if maxBytes <= 0 {
		return ""
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut]
}

func parseHintEvent(line []byte) (hintEvent, bool) {
	var root map[string]any
	if err := json.Unmarshal(line, &root); err != nil || root == nil {
		return hintEvent{}, false
	}
	name := cmp.Or(asString(root["event"]), asString(root["event_name"]))
	if name == "" {
		if kind := asString(root["type"]); kind != "event" && strings.Contains(kind, ".") {
			name = kind
		}
	}
	if name == "" {
		return hintEvent{}, false
	}
	payload := asMap(root["payload"])
	if payload == nil {
		payload = root
	}
	event := hintEvent{
		name:      name,
		sessionID: cmp.Or(asString(payload["session_id"]), asString(root["session_id"])),
		messageID: cmp.Or(asString(payload["message_id"]), asString(root["message_id"])),
		replyTo: cmp.Or(
			asString(payload["reply_to_message_id"]),
			asString(root["reply_to_message_id"]),
			asString(payload["parent_message_id"]),
			asString(root["parent_message_id"]),
			asString(payload["reply_to"]),
			asString(root["reply_to"]),
			asString(payload["parent"]),
			asString(root["parent"]),
		),
	}
	switch name {
	case "delta.text_append":
		event.text = cmp.Or(asString(payload["text"]), asString(root["text"]))
	case "delta.message_done", "message.assistant":
		event.text = pickFinalText(payload, root)
	case "task.status":
		event.status = cmp.Or(asString(payload["status"]), asString(root["status"]))
	}
	return event, true
}

func isTerminalTaskStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "completed", "failed", "errored", "cancelled", "canceled":
		return true
	default:
		return false
	}
}

func pickFinalText(payload, root map[string]any) string {
	for _, container := range []map[string]any{payload, root} {
		for _, key := range []string{"display_text", "text"} {
			if text, ok := container[key].(string); ok && text != "" {
				return text
			}
		}
		if text := transcriptText(container["transcript"]); text != "" {
			return text
		}
		if text := transcriptText(container["message"]); text != "" {
			return text
		}
	}
	return ""
}

func transcriptText(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case map[string]any:
		for _, key := range []string{"display_text", "text"} {
			if text, ok := typed[key].(string); ok && text != "" {
				return text
			}
		}
		switch content := typed["content"].(type) {
		case string:
			if content != "" {
				return content
			}
		case map[string]any:
			if text := asString(content["text"]); text != "" {
				return text
			}
		}
		if items := asSlice(typed["messages"]); len(items) > 0 {
			return transcriptItemsText(items)
		}
	case []any:
		return transcriptItemsText(typed)
	}
	return ""
}

func transcriptItemsText(items []any) string {
	for index := len(items) - 1; index >= 0; index-- {
		item := asMap(items[index])
		if item == nil {
			continue
		}
		if role := asString(item["role"]); role == roleUser {
			continue
		}
		if text := transcriptText(item); text != "" {
			return text
		}
	}
	return ""
}

// subscription owns the live /chat/subscribe request and its parser goroutine.
type subscription struct {
	hint        *streamHint
	cancel      context.CancelFunc
	requestDone chan struct{}
	parserDone  chan struct{}
	desynced    atomic.Bool
}

// deliverChunk hands one response chunk to the parser without ever blocking
// the transport reader. If the bounded channel is full, the NDJSON stream is
// desynchronised (a middle chunk would be dropped), so the hint is stopped
// instead of emitting corrupted text.
func (sub *subscription) deliverChunk(chunks chan<- []byte, chunk []byte) {
	if sub == nil || sub.hint == nil || sub.desynced.Load() || len(chunk) == 0 {
		return
	}
	copied := append([]byte(nil), chunk...)
	select {
	case chunks <- copied:
	default:
		sub.desynced.Store(true)
		sub.hint.desync()
	}
}

func (sub *subscription) SetAck(ackID, sessionID string) {
	if sub != nil && sub.hint != nil {
		sub.hint.setAck(ackID, sessionID)
	}
}

func (sub *subscription) Terminal() bool {
	return sub != nil && sub.hint != nil && sub.hint.terminalState()
}

func (sub *subscription) Stop() {
	if sub == nil {
		return
	}
	sub.cancel()
	<-sub.requestDone
	<-sub.parserDone
	if sub.hint != nil {
		sub.hint.stop()
	}
}

// startSubscription opens /chat/subscribe as a best-effort latency hint. Any
// failure is ignored so polling history still completes the turn.
func (s *Service) startSubscription(ctx context.Context, sessionID string, sink *partialSink) *subscription {
	if sink == nil {
		sink = newPartialSink(nil)
	}
	hint := newStreamHint(sessionID, sink)
	subCtx, cancel := context.WithCancel(ctx)
	chunks := make(chan []byte, hintChunkBuffer)
	sub := &subscription{
		hint:        hint,
		cancel:      cancel,
		requestDone: make(chan struct{}),
		parserDone:  make(chan struct{}),
	}
	go func() {
		defer close(sub.parserDone)
		for {
			select {
			case chunk := <-chunks:
				hint.feed(chunk)
			case <-subCtx.Done():
				return
			}
		}
	}()
	go func() {
		defer close(sub.requestDone)
		body := []byte("{}")
		if sessionID != "" {
			if encoded, err := json.Marshal(map[string]string{"session_id": sessionID}); err == nil {
				body = encoded
			}
		}
		subTimeout := s.Timeout
		if subTimeout < defaultTimeout {
			subTimeout = defaultTimeout
		}
		_, _ = s.Client.StreamRequestContext(subCtx, "POST", subscribePath, body, hatch.StreamOptions{
			Timeout: subTimeout,
			OnBody: func(chunk []byte) {
				sub.deliverChunk(chunks, chunk)
			},
		})
	}()
	return sub
}
