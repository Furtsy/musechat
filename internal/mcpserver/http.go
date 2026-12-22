package mcpserver

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// HTTPHandler serves MCP over a single stateless HTTP endpoint. POST /mcp
// accepts one JSON-RPC request and answers with JSON, or with server-sent
// events when the client asks for text/event-stream (tools/call progress and
// the final response). GET /healthz is unauthenticated; everything else needs
// Authorization: Bearer <apiKey>.
//
// The handler is deliberately loopback-only: the Host header must name
// localhost, 127.0.0.1 or ::1. Bind it to a loopback address.
func (s *Server) HTTPHandler(apiKey string) (http.Handler, error) {
	if s.Backend == nil {
		return nil, errors.New("mcpserver: nil backend")
	}
	if apiKey == "" {
		return nil, errors.New("mcpserver: HTTP transport needs an API key")
	}
	sem := make(chan struct{}, MaxInFlightCalls)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeHTTPJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.Handle("POST /mcp", s.authHTTP(apiKey, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.serveHTTPRequest(w, r, sem)
	})))
	// Streamable HTTP clients may open GET /mcp for server-initiated messages
	// and DELETE /mcp to end a session. Both answer 405 rather than 404: some
	// clients read 404 as "session expired" and reinitialise in a loop.
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Allow", "POST")
		writeHTTPJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		writeHTTPJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
	})
	return loopbackGuard(mux, s.AllowAnyHost), nil
}

func (s *Server) authHTTP(key string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !keyMatches(r.Header.Get("Authorization"), key) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="musechat"`)
			writeHTTPJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

// keyMatches compares digests so neither the length nor the content of the key
// leaks through timing.
func keyMatches(header, key string) bool {
	token, ok := strings.CutPrefix(header, "Bearer ")
	if !ok || key == "" {
		return false
	}
	got, want := sha256.Sum256([]byte(strings.TrimSpace(token))), sha256.Sum256([]byte(key))
	return subtle.ConstantTimeCompare(got[:], want[:]) == 1
}

// supportedProtocolVersion reports whether v is an MCP revision this server
// negotiates.
func supportedProtocolVersion(v string) bool {
	switch v {
	case "2024-11-05", "2025-03-26", ProtocolVersion:
		return true
	}
	return false
}

func (s *Server) serveHTTPRequest(w http.ResponseWriter, r *http.Request, sem chan struct{}) {
	// Since 2025-06-18 clients repeat the negotiated revision in this header,
	// and a server must answer 400 to one it does not support. A missing
	// header is fine: older clients never send it.
	if v := r.Header.Get("MCP-Protocol-Version"); v != "" && !supportedProtocolVersion(v) {
		writeHTTPJSON(w, http.StatusBadRequest, response{JSONRPC: "2.0", Error: &rpcError{Code: -32600, Message: "Unsupported MCP-Protocol-Version " + v}})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, MaxLineBytes)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeHTTPJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "request too large"})
		return
	}
	if !json.Valid(body) {
		writeHTTPJSON(w, http.StatusBadRequest, response{JSONRPC: "2.0", Error: &rpcError{Code: -32700, Message: "Parse error"}})
		return
	}
	var req request
	if err := json.Unmarshal(body, &req); err != nil {
		// A valid JSON array (unsupported batch) or scalar is an invalid request.
		writeHTTPJSON(w, http.StatusBadRequest, response{JSONRPC: "2.0", Error: &rpcError{Code: -32600, Message: "Invalid Request"}})
		return
	}
	if req.JSONRPC != "2.0" || req.Method == "" {
		writeHTTPJSON(w, http.StatusBadRequest, response{JSONRPC: "2.0", ID: rawID(req.ID), Error: &rpcError{Code: -32600, Message: "Invalid Request"}})
		return
	}
	if req.ID == nil {
		// Notifications have no reply. This transport has no async calls, so a
		// cancellation notification is acknowledged and ignored.
		w.WriteHeader(http.StatusAccepted)
		return
	}
	id := rawID(req.ID)
	switch req.Method {
	case "initialize":
		writeHTTPJSON(w, http.StatusOK, response{JSONRPC: "2.0", ID: id, Result: initializeResult(req.Params, s.Version)})
	case "ping":
		writeHTTPJSON(w, http.StatusOK, response{JSONRPC: "2.0", ID: id, Result: map[string]any{}})
	case "tools/list":
		writeHTTPJSON(w, http.StatusOK, response{JSONRPC: "2.0", ID: id, Result: map[string]any{"tools": toolDefinitions}})
	case "tools/call":
		select {
		case sem <- struct{}{}:
		default:
			writeHTTPJSON(w, http.StatusTooManyRequests, response{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32000, Message: "server busy"}})
			return
		}
		defer func() { <-sem }()
		s.callHTTPTool(w, r, id, req.Params)
	case "resources/list", "resources/read", "resources/templates/list":
		select {
		case sem <- struct{}{}:
		default:
			writeHTTPJSON(w, http.StatusTooManyRequests, response{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32000, Message: "server busy"}})
			return
		}
		defer func() { <-sem }()
		s.callHTTPResource(w, r, id, req.Method, req.Params)
	default:
		writeHTTPJSON(w, http.StatusOK, response{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32601, Message: "Method not found"}})
	}
}

func (s *Server) callHTTPTool(w http.ResponseWriter, r *http.Request, id json.RawMessage, raw json.RawMessage) {
	var params toolCallParams
	if err := json.Unmarshal(raw, &params); err != nil {
		writeHTTPJSON(w, http.StatusOK, response{JSONRPC: "2.0", ID: id, Result: failure("invalid tool arguments")})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), CallTimeout)
	defer cancel()

	token := params.progressToken()
	if strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
		events := &sseWriter{w: w, rc: http.NewResponseController(w)}
		events.start()
		result := s.callHTTPToolSSE(ctx, events, token, params)
		events.message(response{JSONRPC: "2.0", ID: id, Result: result})
		return
	}
	writeHTTPJSON(w, http.StatusOK, response{JSONRPC: "2.0", ID: id, Result: s.call(ctx, params.Name, params.Arguments)})
}

// callHTTPToolSSE runs the tool while streaming progress notifications on the
// SSE response. The tool runs in a goroutine so the handler stays the only
// writer to the response body; notifications stop before the final response.
func (s *Server) callHTTPToolSSE(ctx context.Context, events *sseWriter, token any, params toolCallParams) toolResult {
	if token == nil {
		return s.call(ctx, params.Name, params.Arguments)
	}
	events.message(progressNotification(token, 0, toolProgressMessage(params.Name, "started")))
	results := make(chan toolResult, 1)
	go func() { results <- s.call(ctx, params.Name, params.Arguments) }()
	ticker := time.NewTicker(s.progressInterval())
	defer ticker.Stop()
	progress := 0
	for {
		select {
		case result := <-results:
			events.message(progressNotification(token, progress+1, toolProgressMessage(params.Name, "finished")))
			return result
		case <-ticker.C:
			progress++
			events.message(progressNotification(token, progress, toolProgressMessage(params.Name, "running")))
		}
	}
}

func (s *Server) callHTTPResource(w http.ResponseWriter, r *http.Request, id json.RawMessage, method string, raw json.RawMessage) {
	var (
		result any
		rerr   *rpcError
	)
	switch method {
	case "resources/templates/list":
		result = s.resourceTemplates()
	default:
		ctx, cancel := context.WithTimeout(r.Context(), CallTimeout)
		defer cancel()
		if method == "resources/list" {
			result, rerr = s.listResources(ctx)
		} else {
			result, rerr = s.readResource(ctx, raw)
		}
	}
	if rerr != nil {
		writeHTTPJSON(w, http.StatusOK, response{JSONRPC: "2.0", ID: id, Error: rerr})
		return
	}
	writeHTTPJSON(w, http.StatusOK, response{JSONRPC: "2.0", ID: id, Result: result})
}

type sseWriter struct {
	w   http.ResponseWriter
	rc  *http.ResponseController
	err error
}

func (e *sseWriter) start() {
	h := e.w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")
	e.w.WriteHeader(http.StatusOK)
}

func (e *sseWriter) message(v any) {
	if e.err != nil {
		return
	}
	encoded, err := json.Marshal(v)
	if err != nil {
		e.err = err
		return
	}
	if _, err = io.WriteString(e.w, "event: message\ndata: "+string(encoded)+"\n\n"); err != nil {
		e.err = err
		return
	}
	e.err = e.rc.Flush()
}

func writeHTTPJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// loopbackGuard rejects DNS-rebinding and cross-site browser requests whose
// Host or Origin is not loopback. It does not check the peer address: a proxy
// on the machine is still local. allowAnyHost relaxes only the Host check, for
// a deliberately exposed transport.
func loopbackGuard(next http.Handler, allowAnyHost bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !allowAnyHost && !loopbackHostName(r.Host) {
			writeHTTPJSON(w, http.StatusForbidden, map[string]string{"error": "loopback Host required"})
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" && !loopbackOrigin(origin) {
			writeHTTPJSON(w, http.StatusForbidden, map[string]string{"error": "cross-origin request blocked"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func loopbackHostName(hostport string) bool {
	host := hostport
	if name, _, err := net.SplitHostPort(hostport); err == nil {
		host = name
	}
	host = strings.Trim(host, "[]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func loopbackOrigin(origin string) bool {
	u, err := url.Parse(origin)
	return err == nil && u.Host != "" && loopbackHostName(u.Host)
}
