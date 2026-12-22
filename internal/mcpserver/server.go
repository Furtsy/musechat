package mcpserver

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
)

const (
	// ProtocolVersion is the newest MCP revision this server speaks. A client
	// asking for a revision it does not know gets this one, as the spec asks
	// ("SHOULD be the latest version supported by the server").
	ProtocolVersion         = "2025-06-18"
	CallTimeout             = 2 * time.Minute
	MaxToolOutput           = 128 * 1024
	defaultProgressInterval = 3 * time.Second
	// MaxLineBytes caps one incoming JSON-RPC line; longer lines are dropped.
	MaxLineBytes = 1 << 20
	// MaxInFlightCalls caps concurrent tools/call goroutines.
	MaxInFlightCalls = 4

	defaultChatLimit    = 20
	maxChatLimit        = 50
	defaultHistoryLimit = 30
	maxHistoryLimit     = 200
	defaultSearchLimit  = 10
	maxSearchLimit      = 200
)

// Backend supplies the operations exposed by this server.
type Backend interface {
	Ask(ctx context.Context, prompt string, sessionID string) (reply string, newSessionID string, err error)
	Chats(ctx context.Context, limit int) ([]Chat, error)
	History(ctx context.Context, sessionID string, limit int) ([]Message, error)
	Search(ctx context.Context, query, dir string, limit int) ([]SearchHit, error)
	Export(ctx context.Context, opts ExportOptions) ([]ExportedFile, error)
}

type Chat struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	UpdatedAt string `json:"updated_at"`
}

type Message struct {
	ID   string `json:"id,omitempty"`
	Role string `json:"role"`
	Text string `json:"text"`
}

type MatchLine struct {
	Line int    `json:"line"`
	Text string `json:"text"`
}

type SearchHit struct {
	File    string      `json:"file"`
	Score   int         `json:"score"`
	Updated string      `json:"updated,omitempty"`
	Matches []MatchLine `json:"matches"`
}

type ExportOptions struct {
	Dir     string
	Format  string
	Session string
}

type ExportedFile struct {
	SessionID string `json:"session_id"`
	Title     string `json:"title"`
	Path      string `json:"path"`
	Messages  int    `json:"messages"`
}

type Server struct {
	Backend Backend
	// Version is reported as serverInfo.version in the initialize reply.
	Version string
	// ProgressInterval is how often a running tools/call sends
	// notifications/progress when the request carries a progressToken.
	// Zero uses defaultProgressInterval.
	ProgressInterval time.Duration
	// AllowAnyHost relaxes the HTTP Host loopback check for deliberately
	// exposed transports. The Origin check stays strict either way.
	AllowAnyHost bool
}

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

// toolCallParams is the params object of a tools/call request.
type toolCallParams struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
	Meta      *struct {
		ProgressToken json.RawMessage `json:"progressToken"`
	} `json:"_meta"`
}

// progressToken returns the request's progress token when it is a string or
// number, as MCP requires. Other values (and null/absent) produce nil.
func (p toolCallParams) progressToken() any {
	if p.Meta == nil {
		return nil
	}
	raw := bytes.TrimSpace(p.Meta.ProgressToken)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var token any
	if err := dec.Decode(&token); err != nil {
		return nil
	}
	switch token.(type) {
	case string, json.Number:
		return token
	default:
		return nil
	}
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type toolResult struct {
	Content           []contentBlock `json:"content"`
	StructuredContent any            `json:"structuredContent,omitempty"`
	IsError           bool           `json:"isError,omitempty"`
}

type contentBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// Serve reads and writes newline-delimited JSON-RPC messages until input ends.
func (s *Server) Serve(ctx context.Context, input io.Reader, output io.Writer) error {
	if s.Backend == nil {
		return errors.New("mcpserver: nil backend")
	}
	reader := bufio.NewReader(input)
	var writeMu sync.Mutex
	write := func(v any) error {
		encoded, err := json.Marshal(v)
		if err != nil {
			return err
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		if _, err = output.Write(append(encoded, '\n')); err != nil {
			return err
		}
		return nil
	}
	calls := make(map[string]context.CancelFunc)
	var callsMu sync.Mutex
	var pending sync.WaitGroup
	sem := make(chan struct{}, MaxInFlightCalls)
	for {
		line, tooLong, err := readLine(reader, MaxLineBytes)
		if tooLong {
			if e := write(response{JSONRPC: "2.0", ID: nil, Error: &rpcError{Code: -32600, Message: "request too large"}}); e != nil {
				return e
			}
		} else if len(line) > 0 {
			if e := s.handleRequest(ctx, line, write, &callsMu, calls, &pending, sem); e != nil {
				return e
			}
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				return err
			}
			break
		}
	}
	pending.Wait()
	return nil
}

// readLine reads up to the next newline without buffering more than max
// bytes; an oversized line is consumed and reported as tooLong.
func readLine(r *bufio.Reader, max int) (line []byte, tooLong bool, err error) {
	for {
		chunk, e := r.ReadSlice('\n')
		if !tooLong {
			if len(line)+len(chunk) > max {
				tooLong, line = true, nil
			} else {
				line = append(line, chunk...)
			}
		}
		if !errors.Is(e, bufio.ErrBufferFull) {
			return line, tooLong, e
		}
	}
}

func (s *Server) handleRequest(ctx context.Context, line []byte, write func(any) error, callsMu *sync.Mutex, calls map[string]context.CancelFunc, pending *sync.WaitGroup, sem chan struct{}) error {
	if !json.Valid(line) {
		return write(response{JSONRPC: "2.0", ID: nil, Error: &rpcError{Code: -32700, Message: "Parse error"}})
	}
	var req request
	if err := json.Unmarshal(line, &req); err != nil {
		// Valid JSON that is not a request object, such as a batch array this
		// server does not support.
		return write(response{JSONRPC: "2.0", ID: nil, Error: &rpcError{Code: -32600, Message: "Invalid Request"}})
	}
	if req.JSONRPC != "2.0" || req.Method == "" {
		return write(response{JSONRPC: "2.0", ID: rawID(req.ID), Error: &rpcError{Code: -32600, Message: "Invalid Request"}})
	}
	if req.ID == nil {
		// Notifications never receive a response. The only one the server acts
		// on is cancellation of an in-flight request.
		if req.Method == "notifications/cancelled" {
			s.cancel(req.Params, callsMu, calls)
		}
		return nil
	}
	id := rawID(req.ID)
	switch req.Method {
	case "initialize":
		return write(response{JSONRPC: "2.0", ID: id, Result: initializeResult(req.Params, s.Version)})
	case "ping":
		return write(response{JSONRPC: "2.0", ID: id, Result: map[string]any{}})
	case "tools/list":
		return write(response{JSONRPC: "2.0", ID: id, Result: map[string]any{"tools": toolDefinitions}})
	case "tools/call":
		return s.startToolCall(ctx, req, write, callsMu, calls, pending, sem)
	case "resources/list", "resources/read":
		return s.startResourceCall(ctx, req, write, callsMu, calls, pending, sem)
	case "resources/templates/list":
		return write(response{JSONRPC: "2.0", ID: id, Result: s.resourceTemplates()})
	default:
		return write(response{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32601, Message: "Method not found"}})
	}
}

// initializeResult negotiates the protocol version and lists capabilities.
func initializeResult(raw json.RawMessage, serverVersion string) map[string]any {
	if serverVersion == "" {
		serverVersion = "dev"
	}
	var params struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	_ = json.Unmarshal(raw, &params)
	version := params.ProtocolVersion
	if !supportedProtocolVersion(version) {
		version = ProtocolVersion
	}
	return map[string]any{"protocolVersion": version, "capabilities": map[string]any{"tools": map[string]any{}, "resources": map[string]any{"listChanged": false}}, "serverInfo": map[string]string{"name": "musechat", "version": serverVersion}, "instructions": serverInstructions}
}

// startToolCall runs a tools/call request in the background and answers it
// when the tool finishes.
func (s *Server) startToolCall(ctx context.Context, req request, write func(any) error, callsMu *sync.Mutex, calls map[string]context.CancelFunc, pending *sync.WaitGroup, sem chan struct{}) error {
	id := rawID(req.ID)
	var params toolCallParams
	if err := json.Unmarshal(req.Params, &params); err != nil {
		return write(response{JSONRPC: "2.0", ID: id, Result: failure("invalid tool arguments")})
	}
	select {
	case sem <- struct{}{}:
	default:
		return write(response{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32000, Message: "server busy"}})
	}
	callCtx, cancel := context.WithTimeout(ctx, CallTimeout)
	key := requestKey(req.ID)
	callsMu.Lock()
	calls[key] = cancel
	callsMu.Unlock()
	token := params.progressToken()
	pending.Add(1)
	go func() {
		defer pending.Done()
		defer func() { <-sem }()
		defer cancel()
		stopProgress := func() {}
		if token != nil {
			stopProgress = s.startProgress(func(progress int, message string) {
				_ = write(progressNotification(token, progress, message))
			}, toolProgressMessage(params.Name, "started"), toolProgressMessage(params.Name, "running"))
		}
		toolRes := s.call(callCtx, params.Name, params.Arguments)
		stopProgress()
		callsMu.Lock()
		delete(calls, key)
		callsMu.Unlock()
		_ = write(response{JSONRPC: "2.0", ID: id, Result: toolRes})
	}()
	return nil
}

// startProgress emits an immediate progress=0 notification and then one
// notification per interval until the returned stop function is called. The
// stop function waits for the ticker goroutine to exit, so no notification can
// be written after the call's final response.
func (s *Server) startProgress(emit func(progress int, message string), startMessage, tickMessage string) func() {
	stop := make(chan struct{})
	done := make(chan struct{})
	emit(0, startMessage)
	interval := s.progressInterval()
	go func() {
		defer close(done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		progress := 0
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				progress++
				emit(progress, tickMessage)
			}
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			close(stop)
			<-done
		})
	}
}

func (s *Server) progressInterval() time.Duration {
	if s.ProgressInterval > 0 {
		return s.ProgressInterval
	}
	return defaultProgressInterval
}

func toolProgressMessage(name, phase string) string {
	if name == "" {
		return phase
	}
	return name + " " + phase
}

func progressNotification(token any, progress int, message string) map[string]any {
	params := map[string]any{"progressToken": token, "progress": progress}
	if message != "" {
		params["message"] = message
	}
	return map[string]any{"jsonrpc": "2.0", "method": "notifications/progress", "params": params}
}

// startResourceCall runs resources/list or resources/read in the background so
// a slow backend does not block other requests.
func (s *Server) startResourceCall(ctx context.Context, req request, write func(any) error, callsMu *sync.Mutex, calls map[string]context.CancelFunc, pending *sync.WaitGroup, sem chan struct{}) error {
	id := rawID(req.ID)
	select {
	case sem <- struct{}{}:
	default:
		return write(response{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32000, Message: "server busy"}})
	}
	callCtx, cancel := context.WithTimeout(ctx, CallTimeout)
	key := requestKey(req.ID)
	callsMu.Lock()
	calls[key] = cancel
	callsMu.Unlock()
	pending.Add(1)
	go func() {
		defer pending.Done()
		defer func() { <-sem }()
		defer cancel()
		var (
			result any
			rerr   *rpcError
		)
		switch req.Method {
		case "resources/list":
			result, rerr = s.listResources(callCtx)
		case "resources/read":
			result, rerr = s.readResource(callCtx, req.Params)
		}
		callsMu.Lock()
		delete(calls, key)
		callsMu.Unlock()
		if rerr != nil {
			_ = write(response{JSONRPC: "2.0", ID: id, Error: rerr})
			return
		}
		_ = write(response{JSONRPC: "2.0", ID: id, Result: result})
	}()
	return nil
}

// rawID keeps the id as its exact JSON token so large integers and strings are
// echoed back without float64 rounding.
func rawID(raw json.RawMessage) json.RawMessage {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || !json.Valid(raw) {
		return nil
	}
	return raw
}

func (s *Server) cancel(raw json.RawMessage, mu *sync.Mutex, calls map[string]context.CancelFunc) {
	var params struct {
		RequestID json.RawMessage `json:"requestId"`
	}
	if json.Unmarshal(raw, &params) != nil {
		return
	}
	mu.Lock()
	cancel := calls[requestKey(params.RequestID)]
	mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// requestKey canonicalizes a JSON-RPC id so a cancellation's requestId matches
// the id stored for the in-flight call regardless of whitespace or number form.
func requestKey(raw json.RawMessage) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return ""
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var id any
	if err := dec.Decode(&id); err != nil {
		return string(raw)
	}
	canonical, err := json.Marshal(id)
	if err != nil {
		return string(raw)
	}
	return string(canonical)
}

func (s *Server) call(ctx context.Context, name string, raw json.RawMessage) (res toolResult) {
	defer func() {
		if recover() != nil {
			res = failure("backend failure")
		}
	}()
	if err := ctx.Err(); err != nil {
		return failure("call cancelled")
	}
	switch name {
	case "muse_ask":
		var args struct {
			Prompt    string `json:"prompt"`
			SessionID string `json:"session_id"`
		}
		if json.Unmarshal(raw, &args) != nil || strings.TrimSpace(args.Prompt) == "" {
			return failure("prompt is required")
		}
		reply, session, err := s.Backend.Ask(ctx, args.Prompt, args.SessionID)
		if err != nil {
			return failure(shortError(err))
		}
		reply = truncate(reply)
		return toolResult{Content: []contentBlock{{Type: "text", Text: reply}}, StructuredContent: map[string]string{"text": reply, "session_id": session}}
	case "muse_chats":
		limit, err := parseLimit(raw, defaultChatLimit, maxChatLimit)
		if err != nil {
			return failure(err.Error())
		}
		chats, err := s.Backend.Chats(ctx, limit)
		if err != nil {
			return failure(shortError(err))
		}
		return listResult(chats, "chats", len(chats))
	case "muse_history":
		var args struct {
			SessionID string `json:"session_id"`
		}
		if len(bytes.TrimSpace(raw)) > 0 && json.Unmarshal(raw, &args) != nil {
			return failure("invalid arguments")
		}
		limit, err := parseLimit(raw, defaultHistoryLimit, maxHistoryLimit)
		if err != nil {
			return failure(err.Error())
		}
		messages, err := s.Backend.History(ctx, args.SessionID, limit)
		if err != nil {
			return failure(shortError(err))
		}
		return listResult(messages, "messages", len(messages))
	case "muse_search":
		var args struct {
			Query string `json:"query"`
			Dir   string `json:"dir"`
		}
		if json.Unmarshal(raw, &args) != nil || strings.TrimSpace(args.Query) == "" {
			return failure("query is required")
		}
		limit, err := parseLimit(raw, defaultSearchLimit, maxSearchLimit)
		if err != nil {
			return failure(err.Error())
		}
		hits, err := s.Backend.Search(ctx, args.Query, args.Dir, limit)
		if err != nil {
			return failure(shortError(err))
		}
		return listResult(hits, "hits", len(hits))
	case "muse_export":
		var args struct {
			Dir       string `json:"dir"`
			Format    string `json:"format"`
			SessionID string `json:"session_id"`
		}
		if len(bytes.TrimSpace(raw)) > 0 && json.Unmarshal(raw, &args) != nil {
			return failure("invalid arguments")
		}
		if args.Format == "" {
			args.Format = "md"
		}
		if args.Format != "md" && args.Format != "json" && args.Format != "html" {
			return failure("format must be md, json or html")
		}
		files, err := s.Backend.Export(ctx, ExportOptions{Dir: args.Dir, Format: args.Format, Session: args.SessionID})
		if err != nil {
			return failure(shortError(err))
		}
		return listResult(files, "files", len(files))
	default:
		return failure("unknown tool")
	}
}

// parseLimit applies the shared optional-limit contract: absent uses def,
// present must be within 1..max. Tool calls disagree only in their bounds.
func parseLimit(raw json.RawMessage, def, max int) (int, error) {
	var args struct {
		Limit *int `json:"limit"`
	}
	if len(bytes.TrimSpace(raw)) > 0 && json.Unmarshal(raw, &args) != nil {
		return 0, fmt.Errorf("invalid arguments")
	}
	limit := def
	if args.Limit != nil {
		limit = *args.Limit
	}
	if limit < 1 || limit > max {
		return 0, fmt.Errorf("limit must be between 1 and %d", max)
	}
	return limit, nil
}

func failure(message string) toolResult {
	return toolResult{Content: []contentBlock{{Type: "text", Text: truncate(message)}}, IsError: true}
}

// listResult puts items in the text block as JSON and, when the whole list is
// small enough, in structuredContent too: some clients only show the latter.
func listResult(items any, key string, count int) toolResult {
	data, _ := json.Marshal(items)
	res := toolResult{Content: []contentBlock{{Type: "text", Text: truncate(string(data))}}}
	if data != nil && len(data) <= MaxToolOutput {
		res.StructuredContent = map[string]any{key: items, "count": count}
	}
	return res
}

func shortError(err error) string {
	msg := strings.TrimSpace(err.Error())
	if msg == "" {
		return "backend error"
	}
	const limit = 200
	if len(msg) > limit {
		cut := limit
		for cut > 0 && cut < len(msg) && (msg[cut]&0xc0) == 0x80 {
			cut--
		}
		msg = msg[:cut]
	}
	return msg
}

func truncate(s string) string {
	if len(s) <= MaxToolOutput {
		return s
	}
	cut := MaxToolOutput - len("…[truncated]")
	for cut > 0 && cut < len(s) && (s[cut]&0xc0) == 0x80 {
		cut--
	}
	return s[:cut] + "…[truncated]"
}

// serverInstructions tells MCP clients how to discover and reuse chats via
// the tools and resources this server exposes.
const serverInstructions = "musechat exposes Muse conversations. " +
	"Call muse_chats to list recent chats and reuse an id as session_id. " +
	"Call muse_ask with a prompt and optional session_id to ask Muse; omit session_id to start a new chat (the result includes the new session_id). " +
	"Use muse_history for one chat's messages, muse_search for exported files, and muse_export to write chats to disk. " +
	"Individual chats are also readable as resources at muse://chat/{id}."

var toolDefinitions = []map[string]any{
	{
		"name":        "muse_ask",
		"description": `Ask Muse a question and return the reply. Starts a new chat when session_id is omitted; pass a session_id (for example from muse_chats or a previous reply) to continue one. Example: {"prompt":"Summarize my open chats"}`,
		"annotations": map[string]any{"readOnlyHint": false, "openWorldHint": false},
		"inputSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"prompt":     map[string]any{"type": "string", "description": "Question to ask Muse. Required and non-empty."},
				"session_id": map[string]any{"type": "string", "description": "Existing chat id to continue; omit to start a new chat."},
			},
			"required": []string{"prompt"},
		},
	},
	{
		"name":        "muse_chats",
		"description": "List recent Muse chats with id, title and updated_at (newest first), so an id can be reused as session_id in other tools. Optional limit: 1-50, default 20.",
		"annotations": map[string]any{"readOnlyHint": true, "openWorldHint": false},
		"inputSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"limit": map[string]any{"type": "integer", "minimum": 1, "maximum": maxChatLimit, "description": "Maximum chats to return (1-50, default 20)."},
			},
		},
	},
	{
		"name":        "muse_history",
		"description": "Read the user and Muse messages of one chat by session_id (find ids with muse_chats). Optional limit: 1-200, default 30.",
		"annotations": map[string]any{"readOnlyHint": true, "openWorldHint": false},
		"inputSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"session_id": map[string]any{"type": "string", "description": "Chat id from muse_chats."},
				"limit":      map[string]any{"type": "integer", "minimum": 1, "maximum": maxHistoryLimit, "description": "Maximum messages to return (1-200, default 30)."},
			},
		},
	},
	{
		"name":        "muse_search",
		"description": `Search exported Muse chat files in the working directory. Returns matching files with scored line matches. Optional dir is resolved inside the working directory; limit is 1-200, default 10. Example: {"query":"deploy","limit":5}`,
		"annotations": map[string]any{"readOnlyHint": true, "openWorldHint": false},
		"inputSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"query": map[string]any{"type": "string", "description": "Search query. Required and non-empty."},
				"dir":   map[string]any{"type": "string", "description": "Directory inside the working directory to search; omit for the default export directory."},
				"limit": map[string]any{"type": "integer", "minimum": 1, "maximum": maxSearchLimit, "description": "Maximum hits to return (1-200, default 10)."},
			},
			"required": []string{"query"},
		},
	},
	{
		"name":        "muse_export",
		"description": "Export Muse chats to Markdown, JSON or HTML files inside the working directory. Optional session_id narrows to one chat (omit to export all); dir must stay inside the working directory; format defaults to md. Returns the exported file paths.",
		"annotations": map[string]any{"readOnlyHint": false, "openWorldHint": false},
		"inputSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"dir":        map[string]any{"type": "string", "description": "Target directory inside the working directory; defaults to the standard export directory."},
				"format":     map[string]any{"type": "string", "enum": []string{"md", "json", "html"}, "description": "Output format (default md)."},
				"session_id": map[string]any{"type": "string", "description": "Export only this chat id; omit to export all chats."},
			},
		},
	},
}
