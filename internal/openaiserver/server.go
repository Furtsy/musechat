// Package openaiserver exposes a local OpenAI-compatible HTTP API in front of
// a single-connection chat backend. It never logs prompts, replies or keys.
package openaiserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	// MaxBodyBytes caps a request body.
	MaxBodyBytes = 1 << 20
	// DefaultQueueWait is how long a request may wait for a backend slot.
	DefaultQueueWait = 20 * time.Second

	modelID         = "muse"
	sessionHeader   = "X-Muse-Session"
	maxSessionIDLen = 128
	readTimeout     = 30 * time.Second
	headerTimeout   = 10 * time.Second
	idleTimeout     = 60 * time.Second
	writeSlack      = 30 * time.Second
	shutdownGrace   = 5 * time.Second
)

// Asker sends one prompt to the backend. onDelta receives text increments as
// they appear (it may never be called); the returned reply is the full text.
// An empty sessionID asks for a fresh chat.
type Asker interface {
	Ask(ctx context.Context, prompt, sessionID string, onDelta func(string)) (reply, usedSession string, err error)
}

type Config struct {
	Asker     Asker
	APIKey    string
	QueueWait time.Duration // zero means DefaultQueueWait
	// Classify maps a backend error to an HTTP status and error code.
	Classify func(error) (status int, code string)
	// AllowAnyHost relaxes only the Host header check (for --insecure-bind-any).
	// Origin checks stay strict either way.
	AllowAnyHost bool
	// MaxConcurrent is how many backend requests may run at once. Zero or
	// negative means 1. Raise it only when Asker is safe for concurrent asks
	// on different sessions (the rotating account pool is; streamAsker is not).
	MaxConcurrent int
	// EmulateTools accepts tools/tool history and emulates one plain-text
	// TOOLCALL reply per request instead of rejecting them.
	EmulateTools bool
	// LogRequests receives one line per request. It never sees bodies.
	LogRequests func(method, path string, status int, elapsed time.Duration)
}

type server struct {
	cfg     Config
	slot    chan struct{}
	prev    *responseSessions
	metrics *metrics
}

// NewHandler builds the HTTP handler. The API key is required.
func NewHandler(cfg Config) (http.Handler, error) {
	if cfg.Asker == nil || cfg.APIKey == "" {
		return nil, errors.New("openaiserver: Asker and APIKey are required")
	}
	if cfg.QueueWait <= 0 {
		cfg.QueueWait = DefaultQueueWait
	}
	slots := cfg.MaxConcurrent
	if slots <= 0 {
		slots = 1
	}
	s := &server{cfg: cfg, slot: make(chan struct{}, slots), prev: newResponseSessions(), metrics: newMetrics()}
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", requireMethod(http.MethodGet, s.health))
	mux.HandleFunc("/metrics", s.authed(requireMethod(http.MethodGet, s.metricsHandler)))
	mux.HandleFunc("/v1/models", s.authed(requireMethod(http.MethodGet, s.models)))
	mux.HandleFunc("/v1/models/{id}", s.authed(requireMethod(http.MethodGet, s.model)))
	mux.HandleFunc("/v1/chat/completions", s.authed(requireMethod(http.MethodPost, s.completions)))
	mux.HandleFunc("/v1/responses", s.authed(requireMethod(http.MethodPost, s.responses)))
	mux.HandleFunc("/v1/messages", s.authed(requireMethod(http.MethodPost, s.messages)))
	mux.HandleFunc("/v1/messages/count_tokens", s.authed(requireMethod(http.MethodPost, s.countTokens)))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeRouteError(w, r, http.StatusNotFound, "invalid_request_error", "not_found", "Unknown endpoint.")
	})
	return s.guardLoopback(s.instrument(mux)), nil
}

// requireMethod enforces the HTTP method inside an authenticated handler so
// wrong-method requests are answered with the endpoint's JSON error envelope
// (and an Allow header) instead of ServeMux's unauthenticated plain-text 405.
func requireMethod(method string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != method {
			w.Header().Set("Allow", method)
			writeRouteError(w, r, http.StatusMethodNotAllowed, "invalid_request_error", "method_not_allowed", "Method not allowed.")
			return
		}
		next(w, r)
	}
}

func (s *server) metricsHandler(w http.ResponseWriter, _ *http.Request) {
	s.metrics.write(w)
}

// RunWithQueue serves on ln until ctx is cancelled, then shuts down gracefully.
// replyTimeout is the longest a single reply may take; with queueWait it sizes
// WriteTimeout.
func RunWithQueue(ctx context.Context, ln net.Listener, h http.Handler, replyTimeout, queueWait time.Duration) error {
	if queueWait <= 0 {
		queueWait = DefaultQueueWait
	}
	srv := &http.Server{
		Handler:           h,
		ReadHeaderTimeout: headerTimeout,
		ReadTimeout:       readTimeout,
		WriteTimeout:      replyTimeout + queueWait + writeSlack,
		IdleTimeout:       idleTimeout,
	}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownGrace)
	defer cancel()
	err := srv.Shutdown(shutdownCtx)
	if err != nil {
		_ = srv.Close()
	}
	return err
}

func (s *server) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func modelObject(id string) map[string]any {
	return map[string]any{"id": id, "object": "model", "created": 0, "owned_by": "muse"}
}

func (s *server) models(w http.ResponseWriter, _ *http.Request) {
	data := make([]map[string]any, 0, len(modelAliases))
	for _, id := range modelAliases {
		data = append(data, modelObject(id))
	}
	writeJSON(w, http.StatusOK, map[string]any{"object": "list", "data": data})
}

func (s *server) model(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	model, err := requestModel(id)
	if err != nil || id == "" || model != id || strings.ContainsAny(id, `/\`) {
		writeRouteError(w, r, http.StatusNotFound, "invalid_request_error", "model_not_found", "Model not found.")
		return
	}
	writeJSON(w, http.StatusOK, modelObject(model))
}

func (s *server) completions(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, MaxBodyBytes)
	var req chatRequest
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
	var prompt string
	var plan emulationPlan
	if s.cfg.EmulateTools {
		if present(req.Tools) || present(req.ToolChoice) || present(req.Functions) || present(req.FunctionCall) || chatHasToolHistory(req.Messages) {
			prompt, plan, err = chatEmulatedPrompt(req)
			if err != nil {
				writeEmulationError(w, r, "invalid_messages", err)
				return
			}
		} else {
			prompt, err = flatten(req.Messages)
			if err != nil {
				writeError(w, http.StatusBadRequest, "invalid_request_error", "invalid_messages", err.Error())
				return
			}
		}
	} else {
		if err := rejectTools(req.Tools, req.ToolChoice, req.Functions, req.FunctionCall); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request_error", "unsupported_tools", err.Error())
			return
		}
		prompt, err = flatten(req.Messages)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request_error", "invalid_messages", err.Error())
			return
		}
	}
	session := r.Header.Get(sessionHeader)
	if !validSession(session) {
		writeError(w, http.StatusBadRequest, "invalid_request_error", "invalid_session", "Invalid "+sessionHeader+" header.")
		return
	}
	if plan.requireCall && !plan.active {
		writeToolCallRequired(w, r)
		return
	}
	if !s.acquire(w, r.Context()) {
		return
	}
	defer func() { <-s.slot }()
	if req.Stream {
		includeUsage := req.StreamOptions != nil && req.StreamOptions.IncludeUsage
		if plan.active {
			s.streamEmulated(w, r.Context(), prompt, session, model, includeUsage, plan)
			return
		}
		if plan.requireCall {
			writeToolCallRequired(w, r)
			return
		}
		s.stream(w, r.Context(), prompt, session, model, includeUsage)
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
			writeJSON(w, http.StatusOK, completionToolBody(prompt, reply, model, name, args))
			return
		}
	}
	if plan.requireCall {
		writeToolCallRequired(w, r)
		return
	}
	writeJSON(w, http.StatusOK, completionBody(prompt, reply, model))
}

// acquire takes a backend slot, answering 429 if the wait runs out.
func (s *server) acquire(w http.ResponseWriter, ctx context.Context) bool {
	return s.acquireWith(w, ctx, func() {
		writeError(w, http.StatusTooManyRequests, "rate_limit_error", "busy", "Muse is busy with another request. Retry shortly.")
	})
}

// acquireWith is acquire with the caller's 429 body.
func (s *server) acquireWith(w http.ResponseWriter, ctx context.Context, busy func()) bool {
	timer := time.NewTimer(s.cfg.QueueWait)
	defer timer.Stop()
	select {
	case s.slot <- struct{}{}:
		return true
	case <-ctx.Done():
	case <-timer.C:
		w.Header().Set("Retry-After", strconv.Itoa(int(s.cfg.QueueWait.Seconds())+1))
		busy()
	}
	return false
}

func (s *server) classify(err error) (int, string) {
	if s.cfg.Classify != nil {
		return s.cfg.Classify(err)
	}
	return http.StatusBadGateway, "upstream_error"
}

func (s *server) writeBackendError(w http.ResponseWriter, err error) {
	status, code := s.classify(err)
	s.setRetryAfter(w, status)
	writeError(w, status, "api_error", code, "Muse request failed: "+code+".")
}

// setRetryAfter adds Retry-After to a 429 produced by a busy backend.
func (s *server) setRetryAfter(w http.ResponseWriter, status int) {
	if status == http.StatusTooManyRequests {
		w.Header().Set("Retry-After", strconv.Itoa(int(s.cfg.QueueWait.Seconds())+1))
	}
}

// decodeBody reads one JSON value from the capped body and rejects anything
// but whitespace after it, so padding cannot slip past the size limit.
func decodeBody(r io.Reader, v any) error {
	dec := json.NewDecoder(r)
	if err := dec.Decode(v); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		if err == nil {
			return errors.New("unexpected data after JSON value")
		}
		return err
	}
	return nil
}

func writeBodyError(w http.ResponseWriter, err error) {
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) {
		writeError(w, http.StatusRequestEntityTooLarge, "invalid_request_error", "body_too_large", "Request body exceeds 1 MiB.")
		return
	}
	writeError(w, http.StatusBadRequest, "invalid_request_error", "invalid_json", "Request body is not valid JSON.")
}

func validSession(id string) bool {
	if len(id) > maxSessionIDLen {
		return false
	}
	return strings.IndexFunc(id, func(r rune) bool {
		return (r < 'a' || r > 'z') &&
			(r < 'A' || r > 'Z') &&
			(r < '0' || r > '9') &&
			r != '-' && r != '_'
	}) < 0
}
