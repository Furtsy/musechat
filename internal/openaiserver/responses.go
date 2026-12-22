package openaiserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
)

// responsesRequest is the subset of the OpenAI Responses API this server
// understands. Unknown fields are ignored, as OpenAI clients send many.
type responsesRequest struct {
	Model              string          `json:"model"`
	Input              json.RawMessage `json:"input"`
	Instructions       string          `json:"instructions"`
	Stream             bool            `json:"stream"`
	PreviousResponseID string          `json:"previous_response_id"`
	// Store defaults to true, like the OpenAI API. false keeps the response
	// out of the in-memory previous_response_id map.
	Store          *bool           `json:"store"`
	Tools          json.RawMessage `json:"tools"`
	ToolChoice     json.RawMessage `json:"tool_choice"`
	N              json.RawMessage `json:"n"`
	ResponseFormat json.RawMessage `json:"response_format"`
	Stop           json.RawMessage `json:"stop"`
	Text           json.RawMessage `json:"text"`
}

func (r responsesRequest) store() bool {
	return r.Store == nil || *r.Store
}

// responseSessions remembers which Muse chat produced each response so a
// previous_response_id can continue it. The map is bounded: old ids fall out.
type responseSessions struct {
	mu       sync.Mutex
	sessions map[string]string
	order    []string
}

const maxRememberedResponses = 256

func newResponseSessions() *responseSessions {
	return &responseSessions{sessions: map[string]string{}}
}

func (r *responseSessions) put(responseID, session string) {
	if responseID == "" || session == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, seen := r.sessions[responseID]; !seen {
		r.order = append(r.order, responseID)
	}
	r.sessions[responseID] = session
	for len(r.order) > maxRememberedResponses {
		oldest := r.order[0]
		r.order = r.order[1:]
		delete(r.sessions, oldest)
	}
}

func (r *responseSessions) get(responseID string) (string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	session, ok := r.sessions[responseID]
	return session, ok
}

func (s *server) responses(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, MaxBodyBytes)
	var req responsesRequest
	if err := decodeBody(r.Body, &req); err != nil {
		writeBodyError(w, err)
		return
	}
	model, err := requestModel(req.Model)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request_error", "invalid_model", err.Error())
		return
	}
	if err := rejectUnsupportedOptions(req.N, req.ResponseFormat, req.Stop, nil); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request_error", "unsupported_parameter", err.Error())
		return
	}
	if err := rejectResponsesText(req.Text); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request_error", "unsupported_parameter", err.Error())
		return
	}
	var prompt string
	var plan emulationPlan
	if s.cfg.EmulateTools {
		if present(req.Tools) || present(req.ToolChoice) || responsesHasToolHistory(req.Input) {
			prompt, plan, err = responsesEmulatedPrompt(req)
			if err != nil {
				writeEmulationError(w, r, "invalid_input", err)
				return
			}
		} else {
			prompt, err = responsesPrompt(req)
			if err != nil {
				writeError(w, http.StatusBadRequest, "invalid_request_error", "invalid_input", err.Error())
				return
			}
		}
	} else {
		if err := rejectTools(req.Tools, req.ToolChoice); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request_error", "unsupported_tools", err.Error())
			return
		}
		prompt, err = responsesPrompt(req)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request_error", "invalid_input", err.Error())
			return
		}
	}
	session := r.Header.Get(sessionHeader)
	if !validSession(session) {
		writeError(w, http.StatusBadRequest, "invalid_request_error", "invalid_session", "Invalid "+sessionHeader+" header.")
		return
	}
	if req.PreviousResponseID != "" {
		previous, ok := s.prev.get(req.PreviousResponseID)
		if !ok {
			writeError(w, http.StatusBadRequest, "invalid_request_error", "previous_response_not_found", "Unknown previous_response_id.")
			return
		}
		if session == "" {
			session = previous
		}
	}
	if plan.requireCall && !plan.active {
		writeToolCallRequired(w, r)
		return
	}
	if !s.acquire(w, r.Context()) {
		return
	}
	defer func() { <-s.slot }()
	store := req.store()
	if req.Stream {
		if plan.active {
			s.streamEmulatedResponse(w, r.Context(), prompt, session, req.PreviousResponseID, store, model, plan)
			return
		}
		if plan.requireCall {
			writeToolCallRequired(w, r)
			return
		}
		s.streamResponse(w, r.Context(), prompt, session, req.PreviousResponseID, store, model)
		return
	}
	reply, used, err := s.cfg.Asker.Ask(r.Context(), prompt, session, func(string) {})
	if err != nil {
		s.writeBackendError(w, err)
		return
	}
	if used != "" {
		w.Header().Set(sessionHeader, used)
	}
	if plan.active {
		if name, args, _, ok := plan.resolve(reply); ok {
			id := newID("resp_")
			if store {
				s.prev.put(id, used)
			}
			writeJSON(w, http.StatusOK, responseBody(id, time.Now().Unix(), "completed", store, req.PreviousResponseID, []any{
				responseFunctionCall(newID("fc_"), newID("call_"), name, args, "completed"),
			}, usageBody(prompt, reply), model))
			return
		}
	}
	if plan.requireCall {
		writeToolCallRequired(w, r)
		return
	}
	id := newID("resp_")
	if store {
		s.prev.put(id, used)
	}
	writeJSON(w, http.StatusOK, responseBody(id, time.Now().Unix(), "completed", store, req.PreviousResponseID, []any{
		responseMessage(newID("msg_"), reply, "completed"),
	}, usageBody(prompt, reply), model))
}

// streamResponse emits the Responses API event sequence: created, in_progress,
// the output item and content part, text deltas, then the done events and the
// completed response. A backend failure becomes response.failed; there is no
// [DONE] marker in this API.
func (s *server) streamResponse(w http.ResponseWriter, ctx context.Context, prompt, session, previous string, store bool, model string) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	e := &responseSSE{
		w:       w,
		rc:      http.NewResponseController(w),
		id:      newID("resp_"),
		itemID:  newID("msg_"),
		created: time.Now().Unix(),
		store:   store,
		model:   model,
		prompt:  prompt,
		cancel:  cancel,
	}
	e.writeHeaders()
	e.event("response.created", map[string]any{
		"response": responseBody(e.id, e.created, "in_progress", store, previous, []any{}, nil, e.model),
	})
	e.event("response.in_progress", map[string]any{
		"response": responseBody(e.id, e.created, "in_progress", store, previous, []any{}, nil, e.model),
	})
	e.event("response.output_item.added", map[string]any{
		"output_index": 0,
		"item":         responseItem(e.itemID, "", "in_progress"),
	})
	e.event("response.content_part.added", map[string]any{
		"item_id":       e.itemID,
		"output_index":  0,
		"content_index": 0,
		"part":          responsePart(""),
	})
	reply, used, err := s.cfg.Asker.Ask(ctx, prompt, session, e.delta)
	if e.broken {
		return
	}
	if err != nil {
		_, code := s.classify(err)
		e.fail(code)
		return
	}
	if tail, ok := strings.CutPrefix(reply, e.sent.String()); ok {
		if tail != "" {
			e.delta(tail)
		}
	} else if reply != e.sent.String() {
		e.fail("stream_diverged")
		return
	}
	e.event("response.output_text.done", map[string]any{
		"item_id":       e.itemID,
		"output_index":  0,
		"content_index": 0,
		"text":          reply,
	})
	e.event("response.content_part.done", map[string]any{
		"item_id":       e.itemID,
		"output_index":  0,
		"content_index": 0,
		"part":          responsePart(reply),
	})
	e.event("response.output_item.done", map[string]any{
		"output_index": 0,
		"item":         responseItem(e.itemID, reply, "completed"),
	})
	done := map[string]any{
		"response": responseBody(e.id, e.created, "completed", store, previous, []any{
			responseItem(e.itemID, reply, "completed"),
		}, usageBody(prompt, reply), e.model),
	}
	if used != "" {
		// Headers already went out before the backend named the chat, so the
		// completed event repeats it the way chat completions does.
		done["x_muse_session"] = used
		if store {
			s.prev.put(e.id, used)
		}
	}
	e.event("response.completed", done)
}

func (e *responseSSE) writeHeaders() {
	if e.headersSent {
		return
	}
	e.headersSent = true
	h := e.w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")
	e.w.WriteHeader(http.StatusOK)
}

func (e *responseSSE) keepAlive() {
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

func (e *responseSSE) delta(text string) {
	if text == "" || e.broken {
		return
	}
	e.sent.WriteString(text)
	e.event("response.output_text.delta", map[string]any{
		"item_id":       e.itemID,
		"output_index":  0,
		"content_index": 0,
		"delta":         text,
	})
}

func (e *responseSSE) fail(code string) {
	e.event("response.failed", map[string]any{
		"response": responseBody(e.id, e.created, "failed", e.store, "", []any{}, nil, e.model),
		"error":    map[string]any{"code": code, "message": "Muse request failed: " + code + "."},
	})
}

func (e *responseSSE) event(name string, payload map[string]any) {
	if e.broken {
		return
	}
	payload["type"] = name
	payload["sequence_number"] = e.seq
	e.seq++
	data, _ := json.Marshal(payload)
	_, err := fmt.Fprintf(e.w, "event: %s\ndata: %s\n\n", name, data)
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

type responseSSE struct {
	w           http.ResponseWriter
	rc          *http.ResponseController
	id          string
	itemID      string
	created     int64
	seq         int
	store       bool
	model       string
	prompt      string
	sent        strings.Builder
	cancel      context.CancelFunc
	broken      bool
	headersSent bool
}

// responsesPrompt turns the Responses input into the single Muse prompt.
// Instructions are a system message in front of the input messages.
func responsesPrompt(req responsesRequest) (string, error) {
	messages, err := responsesMessages(req.Input)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(req.Instructions) != "" {
		content, _ := json.Marshal(req.Instructions)
		messages = append([]message{{Role: "system", Content: content}}, messages...)
	}
	return flatten(messages)
}

// responsesMessages accepts either a plain string or an array of message
// items. Other item types (tool call records and the like) are unsupported
// input and are refused rather than silently dropped.
func responsesMessages(raw json.RawMessage) ([]message, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, errors.New("input is required")
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		content, _ := json.Marshal(text)
		return []message{{Role: "user", Content: content}}, nil
	}
	var items []struct {
		Role         string          `json:"role"`
		Content      json.RawMessage `json:"content"`
		ToolCalls    json.RawMessage `json:"tool_calls"`
		FunctionCall json.RawMessage `json:"function_call"`
	}
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, errors.New("input must be a string or an array of messages")
	}
	messages := make([]message, 0, len(items))
	for _, item := range items {
		if item.Role == "" {
			return nil, errors.New("input items other than messages (such as tool call records) are not supported")
		}
		content := item.Content
		if len(content) == 0 {
			content = json.RawMessage(`""`)
		}
		messages = append(messages, message{Role: item.Role, Content: content, ToolCalls: item.ToolCalls, FunctionCall: item.FunctionCall})
	}
	if len(messages) == 0 {
		return nil, errors.New("input must contain at least one message with a role")
	}
	return messages, nil
}

func responseBody(id string, created int64, status string, store bool, previous string, output []any, usage map[string]int, model string) map[string]any {
	var previousID any
	if previous != "" {
		previousID = previous
	}
	return map[string]any{
		"id":                   id,
		"object":               "response",
		"created_at":           created,
		"status":               status,
		"error":                nil,
		"incomplete_details":   nil,
		"instructions":         nil,
		"max_output_tokens":    nil,
		"model":                model,
		"output":               output,
		"parallel_tool_calls":  true,
		"previous_response_id": previousID,
		"reasoning":            map[string]any{"effort": nil, "summary": nil},
		"store":                store,
		"temperature":          1.0,
		"text":                 map[string]any{"format": map[string]any{"type": "text"}},
		"tool_choice":          "auto",
		"tools":                []any{},
		"top_p":                1.0,
		"truncation":           "disabled",
		"usage":                usage,
		"user":                 nil,
		"metadata":             map[string]any{},
	}
}

func responseItem(id, text, status string) map[string]any {
	content := []any{}
	if text != "" {
		content = append(content, responsePart(text))
	}
	return map[string]any{
		"type":    "message",
		"id":      id,
		"status":  status,
		"role":    "assistant",
		"content": content,
	}
}

func responseMessage(id, text, status string) map[string]any {
	return responseItem(id, text, status)
}

func responsePart(text string) map[string]any {
	return map[string]any{"type": "output_text", "text": text, "annotations": []any{}}
}

// usageBody is the Responses API usage object built from token estimates; the
// upstream protocol does not report real usage.
func usageBody(prompt, reply string) map[string]int {
	in, out := estimateTokens(prompt), estimateTokens(reply)
	return map[string]int{"input_tokens": in, "output_tokens": out, "total_tokens": in + out}
}
