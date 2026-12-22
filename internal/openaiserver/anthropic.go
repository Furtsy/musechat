package openaiserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
)

// anthropicRequest holds the fields a text-only chat can use; sampling
// parameters are ignored, while tools and non-text content are refused.
type anthropicRequest struct {
	Model          string          `json:"model"`
	System         json.RawMessage `json:"system"`
	Messages       []message       `json:"messages"`
	Stream         bool            `json:"stream"`
	Tools          json.RawMessage `json:"tools"`
	ToolChoice     json.RawMessage `json:"tool_choice"`
	N              json.RawMessage `json:"n"`
	ResponseFormat json.RawMessage `json:"response_format"`
	Stop           json.RawMessage `json:"stop"`
	StopSequences  json.RawMessage `json:"stop_sequences"`
}

func anthropicError(errType, message string) map[string]any {
	return map[string]any{"type": "error", "error": map[string]string{"type": errType, "message": message}}
}

func writeAnthropicError(w http.ResponseWriter, status int, errType, message string) {
	writeJSON(w, status, anthropicError(errType, message))
}

// messages serves POST /v1/messages.
func (s *server) messages(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, MaxBodyBytes)
	var req anthropicRequest
	if err := decodeBody(r.Body, &req); err != nil {
		writeRouteBodyError(w, r, err)
		return
	}
	model, err := requestModel(req.Model)
	if err != nil {
		writeAnthropicError(w, http.StatusBadRequest, "invalid_request_error", err.Error())
		return
	}
	if err := rejectUnsupportedOptions(req.N, req.ResponseFormat, req.Stop, req.StopSequences); err != nil {
		writeAnthropicError(w, http.StatusBadRequest, "invalid_request_error", err.Error())
		return
	}
	var prompt string
	var plan emulationPlan
	prompt, plan, err = s.anthropicPrompt(req)
	if err != nil {
		writeEmulationError(w, r, "invalid_request_error", err)
		return
	}
	session := r.Header.Get(sessionHeader)
	if !validSession(session) {
		writeAnthropicError(w, http.StatusBadRequest, "invalid_request_error", "Invalid "+sessionHeader+" header.")
		return
	}
	if plan.requireCall && !plan.active {
		writeToolCallRequired(w, r)
		return
	}
	if !s.acquireWith(w, r.Context(), func() {
		writeAnthropicError(w, http.StatusTooManyRequests, "rate_limit_error", "Muse is busy with another request. Retry shortly.")
	}) {
		return
	}
	defer func() { <-s.slot }()
	if req.Stream {
		if plan.active {
			s.streamEmulatedAnthropic(w, r.Context(), prompt, session, model, plan)
			return
		}
		if plan.requireCall {
			writeToolCallRequired(w, r)
			return
		}
		s.streamAnthropic(w, r.Context(), prompt, session, model)
		return
	}
	reply, used, err := s.cfg.Asker.Ask(r.Context(), prompt, session, func(string) {})
	if err != nil {
		s.writeAnthropicBackendError(w, err)
		return
	}
	if used != "" {
		w.Header().Set(sessionHeader, used)
	}
	if plan.active {
		if name, args, input, ok := plan.resolve(reply); ok {
			_ = args
			writeJSON(w, http.StatusOK, map[string]any{
				"id": newID("msg_"), "type": "message", "role": "assistant", "model": model,
				"content":     []map[string]any{{"type": "tool_use", "id": newID("toolu_"), "name": name, "input": input}},
				"stop_reason": "tool_use", "stop_sequence": nil,
				"usage": map[string]int{"input_tokens": estimateTokens(prompt), "output_tokens": estimateTokens(reply)},
			})
			return
		}
	}
	if plan.requireCall {
		writeToolCallRequired(w, r)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id": newID("msg_"), "type": "message", "role": "assistant", "model": model,
		"content":     []map[string]string{{"type": "text", "text": reply}},
		"stop_reason": "end_turn", "stop_sequence": nil,
		"usage": map[string]int{"input_tokens": estimateTokens(prompt), "output_tokens": estimateTokens(reply)},
	})
}

// anthropicPrompt builds the Muse prompt for /v1/messages using the same gate
// as the rest of the emulation layer. When tool emulation is enabled, only
// requests with tools/tool history (or an explicit tool_choice) take the
// emulated serialization path; plain text requests keep the normal flatten
// prompt. When tool emulation is disabled, tools and non-text blocks are
// rejected exactly as before.
func (s *server) anthropicPrompt(req anthropicRequest) (string, emulationPlan, error) {
	if s.cfg.EmulateTools {
		if present(req.Tools) || present(req.ToolChoice) || anthropicHasToolHistory(req.Messages) {
			return anthropicEmulatedPrompt(req)
		}
	} else if err := rejectTools(req.Tools, req.ToolChoice); err != nil {
		return "", emulationPlan{}, err
	}
	sysText, err := contentText(req.System)
	if err != nil {
		return "", emulationPlan{}, err
	}
	msgs := req.Messages
	if sys := strings.TrimSpace(sysText); sys != "" {
		raw, _ := json.Marshal(sys)
		msgs = append([]message{{Role: "system", Content: raw}}, msgs...)
	}
	prompt, err := flatten(msgs)
	if err != nil {
		return "", emulationPlan{}, err
	}
	return prompt, emulationPlan{}, nil
}

func (s *server) writeAnthropicBackendError(w http.ResponseWriter, err error) {
	status, code := s.classify(err)
	s.setRetryAfter(w, status)
	writeAnthropicError(w, status, anthropicErrorTypeForStatus(status), "Muse request failed: "+code+".")
}

// anthropicStream reuses sseWriter for the connection and its sent-text record.
type anthropicStream struct {
	sse         *sseWriter
	id          string
	model       string
	inputTokens int
	started     bool
}

func (a *anthropicStream) event(name string, payload map[string]any) {
	if a.sse.broken {
		return
	}
	data, _ := json.Marshal(payload)
	_, err := a.sse.w.Write([]byte("event: " + name + "\ndata: " + string(data) + "\n\n"))
	if err == nil {
		if err = a.sse.rc.Flush(); errors.Is(err, http.ErrNotSupported) {
			err = nil
		}
	}
	if err != nil {
		a.sse.broken = true
		if a.sse.cancel != nil {
			a.sse.cancel()
		}
	}
}

func (a *anthropicStream) writeHeaders() {
	if a.sse.headersSent {
		return
	}
	a.sse.writeHeaders()
}

func (a *anthropicStream) start() {
	if a.started {
		return
	}
	a.started = true
	a.writeHeaders()
	a.event("message_start", map[string]any{"type": "message_start", "message": map[string]any{
		"id": a.id, "type": "message", "role": "assistant", "model": a.model, "content": []any{},
		"stop_reason": nil, "stop_sequence": nil, "usage": map[string]int{"input_tokens": a.inputTokens, "output_tokens": 0},
	}})
	a.event("content_block_start", map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]string{"type": "text", "text": ""}})
}

func (a *anthropicStream) delta(text string) {
	if text == "" || a.sse.broken {
		return
	}
	a.start()
	a.sse.sent.WriteString(text)
	a.text(text)
}

func (a *anthropicStream) text(text string) {
	a.event("content_block_delta", map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]string{"type": "text_delta", "text": text}})
}

func (s *server) streamAnthropic(w http.ResponseWriter, ctx context.Context, prompt, session, model string) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	a := &anthropicStream{
		sse:         &sseWriter{w: w, rc: http.NewResponseController(w), used: session, cancel: cancel},
		id:          newID("msg_"),
		model:       model,
		inputTokens: estimateTokens(prompt),
	}
	reply, used, err := s.cfg.Asker.Ask(ctx, prompt, session, a.delta)
	if a.sse.broken {
		return
	}
	if used != "" {
		a.sse.used = used
	}
	if err != nil {
		if a.started {
			status, code := s.classify(err)
			a.event("error", anthropicError(anthropicErrorTypeForStatus(status), "Muse request failed: "+code+"."))
		} else {
			s.writeAnthropicBackendError(w, err)
		}
		return
	}
	a.start()
	sent := a.sse.sent.String()
	if tail, ok := strings.CutPrefix(reply, sent); ok {
		if tail != "" {
			a.text(tail)
		}
	} else if reply != sent {
		a.event("error", anthropicError("api_error", "Muse rewrote the reply while streaming."))
		return
	}
	a.event("content_block_stop", map[string]any{"type": "content_block_stop", "index": 0})
	a.event("message_delta", map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": "end_turn", "stop_sequence": nil}, "usage": map[string]int{"output_tokens": estimateTokens(reply)}})
	a.event("message_stop", map[string]any{"type": "message_stop"})
}
