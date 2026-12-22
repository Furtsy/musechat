package openaiserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
)

// sseWriter writes chat.completion.chunk events. Headers go out lazily so a
// backend failure before any output can still be a normal JSON error.
type sseWriter struct {
	w       http.ResponseWriter
	rc      *http.ResponseController
	id      string
	created int64
	model   string
	prompt  string
	// includeUsage asks for the OpenAI stream_options.include_usage final
	// chunk carrying estimated token usage. The upstream protocol has no real
	// usage counts.
	includeUsage bool
	started      bool
	sent         strings.Builder
	// used names the session the reply belongs to. It is stamped on the first
	// write, so a freshly created session reaches the response header only when
	// the backend produced no delta before returning. The final chunk always
	// carries it as x_muse_session.
	used string
	// cancel stops the backend once the client is gone; broken then silences
	// every later write and delta so nothing keeps accumulating.
	cancel      context.CancelFunc
	broken      bool
	headersSent bool
}

func (s *server) stream(w http.ResponseWriter, ctx context.Context, prompt, session, model string, includeUsage bool) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	sse := &sseWriter{
		w: w, rc: http.NewResponseController(w), id: newID("chatcmpl-"), created: time.Now().Unix(),
		model: model, prompt: prompt, includeUsage: includeUsage, used: session, cancel: cancel,
	}
	reply, used, err := s.cfg.Asker.Ask(ctx, prompt, session, sse.delta)
	if sse.broken {
		return
	}
	if used != "" {
		sse.used = used
	}
	if err != nil {
		if sse.started {
			_, code := s.classify(err)
			sse.fail(errorBody("api_error", code, "Muse request failed: "+code+"."))
		} else {
			s.writeBackendError(w, err)
		}
		return
	}
	sse.finish(reply)
}

// writeHeaders sends the SSE response headers exactly once.
func (e *sseWriter) writeHeaders() {
	if e.headersSent {
		return
	}
	e.headersSent = true
	h := e.w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")
	if e.used != "" {
		h.Set(sessionHeader, e.used)
	}
	e.w.WriteHeader(http.StatusOK)
}

// keepAlive commits the SSE headers and writes an SSE comment before a slow
// buffered backend call starts, so clients do not time out waiting for the
// first byte. A comment line is ignored by standard SSE parsers.
func (e *sseWriter) keepAlive() {
	if e.broken {
		return
	}
	e.writeHeaders()
	_, err := e.w.Write([]byte(": keepalive\n\n"))
	if err == nil {
		if err = e.rc.Flush(); errors.Is(err, http.ErrNotSupported) {
			err = nil
		}
	}
	if err != nil {
		e.broken = true
		if e.cancel != nil {
			e.cancel()
		}
	}
}

func (e *sseWriter) start() {
	if e.started {
		return
	}
	e.started = true
	e.writeHeaders()
	e.chunk(map[string]any{"role": "assistant"}, nil)
}

func (e *sseWriter) delta(text string) {
	if text == "" || e.broken {
		return
	}
	e.start()
	e.sent.WriteString(text)
	e.chunk(map[string]any{"content": text}, nil)
}

// finish emits any tail the backend only delivered with the final text, then
// the stop chunk and [DONE]. A final text that does not extend what was
// already sent means the backend rewrote the answer: sending a truncated
// prefix with finish_reason "stop" would look complete, so report the
// divergence instead.
func (e *sseWriter) finish(reply string) {
	e.start()
	if tail, ok := strings.CutPrefix(reply, e.sent.String()); ok {
		if tail != "" {
			e.chunk(map[string]any{"content": tail}, nil)
		}
	} else if reply != e.sent.String() {
		e.fail(errorBody("api_error", "stream_diverged", "Muse rewrote the reply while streaming."))
		return
	}
	stop := "stop"
	e.chunk(map[string]any{}, &stop)
	if e.includeUsage {
		e.usageChunk(chatUsage(e.prompt, reply))
	}
	e.raw("[DONE]")
}

// usageChunk is the extra stream_options.include_usage chunk OpenAI clients
// expect after the stop chunk: no choices, the estimated usage object, and the
// created session id repeated for consistency with the final chunk.
func (e *sseWriter) usageChunk(usage map[string]int) {
	payload := map[string]any{
		"id":      e.id,
		"object":  "chat.completion.chunk",
		"created": e.created,
		"model":   e.model,
		"choices": []any{},
		"usage":   usage,
	}
	if e.used != "" {
		payload["x_muse_session"] = e.used
	}
	eventJSON, _ := json.Marshal(payload)
	e.raw(string(eventJSON))
}

func (e *sseWriter) fail(payload map[string]any) {
	eventJSON, _ := json.Marshal(payload)
	e.raw(string(eventJSON))
	e.raw("[DONE]")
}

func (e *sseWriter) chunk(delta map[string]any, finish *string) {
	payload := map[string]any{
		"id":      e.id,
		"object":  "chat.completion.chunk",
		"created": e.created,
		"model":   e.model,
		"choices": []map[string]any{{"index": 0, "delta": delta, "finish_reason": finish}},
	}
	if e.includeUsage {
		payload["usage"] = nil
	}
	// The response header is sent before a new chat's id is known whenever the
	// backend streams first, so the final chunk repeats the id for the client.
	if finish != nil && e.used != "" {
		payload["x_muse_session"] = e.used
	}
	eventJSON, _ := json.Marshal(payload)
	e.raw(string(eventJSON))
}

func (e *sseWriter) raw(payload string) {
	if e.broken {
		return
	}
	_, err := e.w.Write([]byte("data: " + payload + "\n\n"))
	if err == nil {
		// Writers without flush support are fine; only real failures count.
		if err = e.rc.Flush(); errors.Is(err, http.ErrNotSupported) {
			err = nil
		}
	}
	if err != nil {
		e.broken = true
		if e.cancel != nil {
			e.cancel()
		}
	}
}
