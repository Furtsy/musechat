// Package chattest provides an in-process fake Hatch VM for tests of the chat
// layer and of packages built on it. It never touches the network.
package chattest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/Furtsy/musechat/internal/noise"
	"github.com/Furtsy/musechat/internal/proto"
)

// Options tunes the mock server.
type Options struct {
	// FailStream makes /chat/stream answer 500.
	FailStream bool
	// NotReadyStreams makes the first N /chat/stream requests answer 502
	// startup_not_ready without taking the prompt, as a VM that is still waking.
	NotReadyStreams int
	// NotReadyDelay stalls each startup_not_ready answer.
	NotReadyDelay time.Duration
	// AckID is the message id acknowledged for a prompt (default user-1).
	AckID string
	// StaticHistory replaces the generated /chat/history events.
	StaticHistory []any
	// Sessions is returned by /api/session/list.
	Sessions []any
	// SessionsStatus makes /api/session/list answer with this HTTP status
	// (for example 401 or 500) instead of a session list.
	SessionsStatus int
	// HandshakeDelay stalls the Noise handshake before the server answers.
	HandshakeDelay time.Duration
	// HistoryDelay stalls every /chat/history answer.
	// HistoryStatus makes /chat/history answer with this HTTP status.
	HistoryDelay  time.Duration
	HistoryStatus int
	// HistoryStatusAfter lets that many history requests succeed first.
	HistoryStatusAfter int
	// Handler answers routes the mock does not know. It receives the request
	// verb, path (with query string) and body, and returns an HTTP status
	// (0 means 200) and the JSON response body.
	Handler func(method, path string, body []byte) (status int, response any)
}

// Server is an in-process Hatch VM: a Noise WebSocket speaking the real
// transport framing, answering a handful of routes.
type Server struct {
	server *httptest.Server
	mu     sync.Mutex
	conn   *websocket.Conn
	state  mockState
}

type mockState struct {
	prompt       string
	prompts      int
	notReady     int
	historyCalls int
}

// Start runs a mock server that is closed when the test ends.
func Start(t *testing.T, options Options) *Server {
	t.Helper()
	mock := &Server{state: mockState{}}
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	mock.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		mock.mu.Lock()
		mock.conn = conn
		mock.mu.Unlock()
		defer func() { _ = conn.Close() }()
		runMockConnection(t, conn, mock, options)
	}))
	t.Cleanup(func() {
		mock.mu.Lock()
		if mock.conn != nil {
			_ = mock.conn.Close()
		}
		mock.mu.Unlock()
		mock.server.Close()
	})
	return mock
}

// URL is the ws:// address to give hatch.NewWithURL.
func (m *Server) URL() string {
	return "ws" + strings.TrimPrefix(m.server.URL, "http") + "/v1/noise"
}

// HistoryCount returns how many history requests arrived.
func (m *Server) HistoryCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state.historyCalls
}

// PromptCount is how many /chat/stream requests reached the server.
func (m *Server) PromptCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state.prompts
}

// CloseConn drops the live connection.
func (m *Server) CloseConn() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.conn != nil {
		_ = m.conn.Close()
	}
}

// mockPeer is the server end of one encrypted mock connection.
type mockPeer struct {
	conn        *websocket.Conn
	send        *noise.CipherState
	nextChunkID uint64
}

// chunkSet collects the chunks of one fragmented transport message.
type chunkSet struct {
	total uint32
	parts map[uint32][]byte
}

func runMockConnection(t *testing.T, conn *websocket.Conn, mock *Server, options Options) {
	finish, ok := acceptHandshake(conn, options.HandshakeDelay)
	if !ok {
		return
	}
	peer := &mockPeer{conn: conn, send: finish.Send, nextChunkID: 1}
	chunks := map[uint64]*chunkSet{}
	for {
		messageType, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		if messageType != websocket.BinaryMessage {
			continue
		}
		payload, ok := reassembleChunks(chunks, finish.Recv, data)
		if !ok {
			continue
		}
		streamID, request, ok := decodeMockRequest(payload)
		if !ok {
			continue
		}
		peer.routeRequest(mock, options, streamID, request)
	}
}

// acceptHandshake runs the responder side of the Noise handshake.
func acceptHandshake(conn *websocket.Conn, delay time.Duration) (*noise.HandshakeResult, bool) {
	responder, err := noise.NewResponder()
	if err != nil {
		return nil, false
	}
	_, message1, err := conn.ReadMessage()
	if err != nil {
		return nil, false
	}
	if _, err := responder.ReadMessage1(message1); err != nil {
		return nil, false
	}
	time.Sleep(delay)
	message2, err := responder.WriteMessage2([]byte("mock-attestation"))
	if err != nil {
		return nil, false
	}
	if err := conn.WriteMessage(websocket.BinaryMessage, message2); err != nil {
		return nil, false
	}
	_, message3, err := conn.ReadMessage()
	if err != nil {
		return nil, false
	}
	finish, err := responder.ReadMessage3(message3)
	if err != nil {
		return nil, false
	}
	return finish, true
}

// reassembleChunks decrypts one frame and returns the full message once its
// last chunk has arrived.
func reassembleChunks(chunks map[uint64]*chunkSet, recv *noise.CipherState, data []byte) ([]byte, bool) {
	plaintext, err := recv.Decrypt(nil, data)
	if err != nil || len(plaintext) == 0 {
		return nil, false
	}
	frame, err := proto.DecodeNoiseTransportFrame(plaintext)
	if err != nil {
		return nil, false
	}
	if frame.TotalChunks == 0 {
		frame.TotalChunks = 1
	}
	set := chunks[frame.ChunkID]
	if set == nil {
		set = &chunkSet{parts: map[uint32][]byte{}}
		chunks[frame.ChunkID] = set
	}
	set.parts[frame.ChunkIndex] = append([]byte(nil), frame.Payload...)
	set.total = frame.TotalChunks
	if uint32(len(set.parts)) < set.total {
		return nil, false
	}
	ordered := make([]byte, 0)
	for index := uint32(0); index < set.total; index++ {
		ordered = append(ordered, set.parts[index]...)
	}
	delete(chunks, frame.ChunkID)
	return ordered, true
}

func decodeMockRequest(payload []byte) (uint64, proto.ApplicationRequest, bool) {
	service, err := proto.DecodeServiceRequest(payload)
	if err != nil {
		return 0, proto.ApplicationRequest{}, false
	}
	serviceFrame, err := proto.DecodeServiceFrame(service.Payload)
	if err != nil || serviceFrame.Request == nil {
		return 0, proto.ApplicationRequest{}, false
	}
	request, err := proto.DecodeApplicationRequest(serviceFrame.Request)
	if err != nil {
		return 0, proto.ApplicationRequest{}, false
	}
	return serviceFrame.StreamID, request, true
}

// replyJSON writes one complete JSON response for the given stream.
func (p *mockPeer) replyJSON(streamID uint64, status int, body any) {
	payload, _ := json.Marshal(body)
	app := proto.EncodeApplicationResponse(proto.ApplicationResponse{
		Status:  int32(status),
		Body:    payload,
		EndBody: true,
	})
	serviceResponse := proto.EncodeServiceResponse(proto.EncodeServiceFrameResponse(streamID, app))
	envelope := proto.EncodeNoiseTransportFrame(proto.NoiseTransportFrame{
		ChunkID:     p.nextChunkID,
		ChunkIndex:  0,
		TotalChunks: 1,
		Payload:     serviceResponse,
	})
	p.nextChunkID++
	encrypted, err := p.send.Encrypt(nil, envelope)
	if err == nil {
		_ = p.conn.WriteMessage(websocket.BinaryMessage, encrypted)
	}
}

func (p *mockPeer) routeRequest(mock *Server, options Options, streamID uint64, request proto.ApplicationRequest) {
	path := request.Path
	if index := strings.IndexByte(path, '?'); index >= 0 {
		path = path[:index]
	}
	switch path {
	case "/chat/stream":
		p.replyStream(mock, options, streamID, request.Body)
	case "/api/session/list":
		if options.SessionsStatus != 0 {
			p.replyJSON(streamID, options.SessionsStatus, map[string]any{"error": "session list failed"})
			return
		}
		p.replyJSON(streamID, 200, map[string]any{"result": map[string]any{"sessions": options.Sessions}})
	case "/model":
		p.replyJSON(streamID, 200, map[string]any{"model": "mock-model"})
	case "/echo":
		var body any
		_ = json.Unmarshal(request.Body, &body)
		p.replyJSON(streamID, 200, body)
	case "/chat/history":
		p.replyHistory(mock, options, streamID)
	default:
		if options.Handler != nil {
			status, response := options.Handler(request.Verb, request.Path, request.Body)
			if status == 0 {
				status = 200
			}
			p.replyJSON(streamID, status, response)
			return
		}
		p.replyJSON(streamID, 404, map[string]any{"error": "no route " + path})
	}
}

func (p *mockPeer) replyStream(mock *Server, options Options, streamID uint64, requestBody []byte) {
	var body map[string]any
	_ = json.Unmarshal(requestBody, &body)
	mock.mu.Lock()
	if mock.state.notReady < options.NotReadyStreams {
		mock.state.notReady++
		mock.mu.Unlock()
		time.Sleep(options.NotReadyDelay)
		p.replyJSON(streamID, 502, map[string]any{"ok": false, "error": map[string]any{"code": "startup_not_ready", "message": "chat.stream is not available until daemon startup completes"}})
		return
	}
	mock.state.prompt = stringValue(body["message"])
	mock.state.prompts++
	mock.mu.Unlock()
	if options.FailStream {
		p.replyJSON(streamID, 500, map[string]any{"error": "stream rejected"})
		return
	}
	ack := options.AckID
	if ack == "" {
		ack = "user-1"
	}
	p.replyJSON(streamID, 200, map[string]any{"message_id": ack})
}

func (p *mockPeer) replyHistory(mock *Server, options Options, streamID uint64) {
	mock.mu.Lock()
	mock.state.historyCalls++
	calls := mock.state.historyCalls
	prompt := mock.state.prompt
	mock.mu.Unlock()
	time.Sleep(options.HistoryDelay)
	if options.HistoryStatus != 0 && calls > options.HistoryStatusAfter {
		p.replyJSON(streamID, options.HistoryStatus, map[string]any{"error": "refused"})
		return
	}
	if options.StaticHistory != nil {
		p.replyJSON(streamID, 200, map[string]any{"result": map[string]any{"chat_events": options.StaticHistory}})
		return
	}
	events := []any{map[string]any{
		"message_id":   "user-1",
		"event_name":   "message.user",
		"display_text": prompt,
	}}
	if calls >= 2 {
		events = append(events, map[string]any{
			"message_id":   "assistant-1",
			"event_name":   "message.assistant",
			"display_text": "Hello from mock",
		})
	}
	p.replyJSON(streamID, 200, map[string]any{"result": map[string]any{"chat_events": events}})
}

func stringValue(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}
