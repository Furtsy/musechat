package chat_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/Furtsy/musechat/internal/chat"
	"github.com/Furtsy/musechat/internal/hatch"
	"github.com/Furtsy/musechat/internal/httpx"
	"github.com/Furtsy/musechat/internal/noise"
	"github.com/Furtsy/musechat/internal/proto"
	"github.com/Furtsy/musechat/internal/state"
)

type streamMockOptions struct {
	AckDelay          time.Duration
	AckID             string
	AckNoID           bool
	AckReset          bool
	HistoryFinal      string
	HistoryDelay      time.Duration
	History           func(call int, prompt string) []any
	SubscribeStatus   int
	Subscribe         func(sessionID string, send func(string))
	SubscribeAfterAck bool
}

type streamMockChunkSet struct {
	total uint32
	parts map[uint32][]byte
}

type streamMock struct {
	server           *httptest.Server
	options          streamMockOptions
	mu               sync.Mutex
	conn             *websocket.Conn
	send             *noise.CipherState
	sendMu           sync.Mutex
	nextChunk        uint64
	prompt           string
	historyCalls     int
	firstHistoryOnce sync.Once
	firstHistory     chan struct{}
	streamAckedOnce  sync.Once
	streamAcked      chan struct{}
}

func startStreamMock(t *testing.T, options streamMockOptions) *streamMock {
	t.Helper()
	if options.AckID == "" {
		options.AckID = "user-1"
	}
	if options.HistoryFinal == "" {
		options.HistoryFinal = "Hello from mock"
	}
	mock := &streamMock{
		options:      options,
		nextChunk:    1,
		firstHistory: make(chan struct{}),
		streamAcked:  make(chan struct{}),
	}
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	mock.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		responder, err := noise.NewResponder()
		if err != nil {
			return
		}
		_, message1, err := conn.ReadMessage()
		if err != nil {
			return
		}
		if _, err := responder.ReadMessage1(message1); err != nil {
			return
		}
		message2, err := responder.WriteMessage2(nil)
		if err != nil {
			return
		}
		if err := conn.WriteMessage(websocket.BinaryMessage, message2); err != nil {
			return
		}
		_, message3, err := conn.ReadMessage()
		if err != nil {
			return
		}
		finish, err := responder.ReadMessage3(message3)
		if err != nil {
			return
		}
		mock.mu.Lock()
		mock.conn = conn
		mock.send = finish.Send
		mock.mu.Unlock()

		chunks := map[uint64]*streamMockChunkSet{}
		for {
			messageType, data, err := conn.ReadMessage()
			if err != nil {
				return
			}
			if messageType != websocket.BinaryMessage {
				continue
			}
			plaintext, err := finish.Recv.Decrypt(nil, data)
			if err != nil || len(plaintext) == 0 {
				continue
			}
			transport, err := proto.DecodeNoiseTransportFrame(plaintext)
			if err != nil {
				continue
			}
			total := transport.TotalChunks
			if total == 0 {
				total = 1
			}
			set := chunks[transport.ChunkID]
			if set == nil {
				set = &streamMockChunkSet{parts: map[uint32][]byte{}}
				chunks[transport.ChunkID] = set
			}
			set.parts[transport.ChunkIndex] = append([]byte(nil), transport.Payload...)
			set.total = total
			if uint32(len(set.parts)) < set.total {
				continue
			}
			ordered := make([]byte, 0)
			for index := uint32(0); index < set.total; index++ {
				ordered = append(ordered, set.parts[index]...)
			}
			delete(chunks, transport.ChunkID)
			streamID, request, ok := decodeStreamMockRequest(ordered)
			if !ok {
				continue
			}
			go mock.handle(streamID, request)
		}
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

func decodeStreamMockRequest(payload []byte) (uint64, proto.ApplicationRequest, bool) {
	service, err := proto.DecodeServiceRequest(payload)
	if err != nil {
		return 0, proto.ApplicationRequest{}, false
	}
	frame, err := proto.DecodeServiceFrame(service.Payload)
	if err != nil || frame.Request == nil {
		return 0, proto.ApplicationRequest{}, false
	}
	request, err := proto.DecodeApplicationRequest(frame.Request)
	if err != nil {
		return 0, proto.ApplicationRequest{}, false
	}
	return frame.StreamID, request, true
}

func (m *streamMock) URL() string {
	return "ws" + strings.TrimPrefix(m.server.URL, "http") + "/v1/noise"
}

func (m *streamMock) sendService(streamID uint64, frame []byte) {
	m.sendMu.Lock()
	defer m.sendMu.Unlock()
	chunkID := m.nextChunk
	m.nextChunk++
	envelope := proto.EncodeNoiseTransportFrame(proto.NoiseTransportFrame{
		ChunkID:     chunkID,
		ChunkIndex:  0,
		TotalChunks: 1,
		Payload:     frame,
	})
	m.mu.Lock()
	send := m.send
	conn := m.conn
	m.mu.Unlock()
	if send == nil || conn == nil {
		return
	}
	encrypted, err := send.Encrypt(nil, envelope)
	if err != nil {
		return
	}
	_ = conn.WriteMessage(websocket.BinaryMessage, encrypted)
}

func (m *streamMock) sendResponse(streamID uint64, status int, body string, end bool) {
	app := proto.EncodeApplicationResponse(proto.ApplicationResponse{
		Status:  int32(status),
		Body:    []byte(body),
		EndBody: end,
	})
	m.sendService(streamID, proto.EncodeServiceResponse(proto.EncodeServiceFrameResponse(streamID, app)))
}

func (m *streamMock) sendReset(streamID uint64, code uint64, reason string) {
	m.sendService(streamID, proto.EncodeServiceResponse(proto.EncodeServiceFrameReset(streamID, proto.Reset{Code: code, Reason: reason})))
}

func (m *streamMock) handle(streamID uint64, request proto.ApplicationRequest) {
	path := request.Path
	if index := strings.IndexByte(path, '?'); index >= 0 {
		path = path[:index]
	}
	switch path {
	case "/chat/subscribe":
		var body map[string]any
		_ = json.Unmarshal(request.Body, &body)
		sessionID, _ := body["session_id"].(string)
		status := m.options.SubscribeStatus
		if status == 0 {
			status = 200
		}
		if status != 200 {
			m.sendResponse(streamID, status, `{"error":"subscribe rejected"}`, true)
			return
		}
		if m.options.Subscribe != nil {
			if m.options.SubscribeAfterAck {
				select {
				case <-m.streamAcked:
				case <-time.After(time.Second):
				}
				time.Sleep(10 * time.Millisecond)
			}
			m.options.Subscribe(sessionID, func(line string) {
				m.sendResponse(streamID, 200, line, false)
			})
		}
	case "/chat/stream":
		var body map[string]any
		_ = json.Unmarshal(request.Body, &body)
		message, _ := body["message"].(string)
		sessionID, _ := body["session_id"].(string)
		m.mu.Lock()
		m.prompt = message
		m.mu.Unlock()
		if m.options.AckDelay > 0 {
			time.Sleep(m.options.AckDelay)
		}
		if m.options.AckReset {
			m.sendReset(streamID, 1, "soft failure")
			m.streamAckedOnce.Do(func() { close(m.streamAcked) })
			return
		}
		ackBody := map[string]any{"session_id": sessionID}
		if !m.options.AckNoID {
			ackBody["message_id"] = m.options.AckID
		}
		ack, _ := json.Marshal(ackBody)
		m.sendResponse(streamID, 200, string(ack), true)
		m.streamAckedOnce.Do(func() { close(m.streamAcked) })
	case "/chat/history":
		m.mu.Lock()
		m.historyCalls++
		call := m.historyCalls
		prompt := m.prompt
		m.mu.Unlock()
		m.firstHistoryOnce.Do(func() { close(m.firstHistory) })
		if m.options.HistoryDelay > 0 {
			time.Sleep(m.options.HistoryDelay)
		}
		var events []any
		if m.options.History != nil {
			events = m.options.History(call, prompt)
		} else {
			events = []any{
				map[string]any{"message_id": "user-1", "event_name": "message.user", "display_text": prompt},
				map[string]any{"message_id": "assistant-1", "event_name": "message.assistant", "display_text": m.options.HistoryFinal},
			}
		}
		payload, _ := json.Marshal(map[string]any{"result": map[string]any{"chat_events": events}})
		m.sendResponse(streamID, 200, string(payload), true)
	default:
		m.sendResponse(streamID, 404, `{"error":"no route"}`, true)
	}
}

func newStreamService(t *testing.T, mock *streamMock, timeout time.Duration) (*hatch.Client, *chat.Service) {
	t.Helper()
	st := &state.State{Cookies: map[string]string{}}
	client := hatch.NewWithURL(st, httpx.New(nil, ""), mock.URL(), timeout, nil)
	if err := client.Connect(); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	service := chat.New(client, st, timeout, nil)
	service.PollInterval = 20 * time.Millisecond
	return client, service
}

func TestSendStreamStartsPollingBeforeAck(t *testing.T) {
	mock := startStreamMock(t, streamMockOptions{
		AckDelay:     300 * time.Millisecond,
		HistoryFinal: "Answer after ack",
	})
	client, service := newStreamService(t, mock, 5*time.Second)
	defer client.Close()

	type result struct {
		text string
		err  error
	}
	results := make(chan result, 1)
	go func() {
		text, _, _, err := service.SendStream(context.Background(), "hello", "", false, nil)
		results <- result{text: text, err: err}
	}()

	select {
	case <-mock.firstHistory:
		// The first history poll fired while the stream ack was still delayed.
	case <-time.After(200 * time.Millisecond):
		client.Close()
		t.Fatal("first history poll waited for the delayed acknowledgement")
	}
	select {
	case res := <-results:
		if res.err != nil || res.text != "Answer after ack" {
			t.Fatalf("SendStream = %q, %v", res.text, res.err)
		}
	case <-time.After(3 * time.Second):
		client.Close()
		t.Fatal("SendStream did not finish after the ack arrived")
	}
}

func TestSendStreamSubscribePartialThenPollingFinal(t *testing.T) {
	mock := startStreamMock(t, streamMockOptions{
		HistoryDelay:      80 * time.Millisecond,
		HistoryFinal:      "Authoritative final",
		SubscribeAfterAck: true,
		Subscribe: func(sessionID string, send func(string)) {
			lines := []string{
				fmt.Sprintf(`{"type":"event","seq":1,"event":"delta.text_append","payload":{"session_id":%q,"message_id":"assistant-msg-a1","reply_to_message_id":"assistant-msg-user-1","text":"Live "}}`, sessionID),
				fmt.Sprintf(`{"type":"event","seq":2,"event":"delta.text_append","payload":{"session_id":%q,"message_id":"assistant-msg-a1","reply_to_message_id":"user-1","text":"partial"}}`, sessionID),
				`{"type":"event","seq":3,"event":"delta.text_append","payload":{"session_id":"other-session","text":"WRONG"}}`,
				`{"type":"event","seq":4,"event":"delta.text_append","payload":{"session_id":"` + sessionID + `","message_id":"assistant-msg-a1","reply_to_message_id":"user-2","text":"WRONG2"}}`,
				fmt.Sprintf(`{"type":"event","seq":5,"event":"delta.message_done","payload":{"session_id":%q,"message_id":"assistant-msg-a1","display_text":"Subscribe final"}}`, sessionID),
				fmt.Sprintf(`{"type":"event","seq":6,"event":"task.status","payload":{"session_id":%q,"status":"completed","task_id":"t1"}}`, sessionID),
			}
			for _, line := range lines {
				send(line + "\n")
				time.Sleep(2 * time.Millisecond)
			}
		},
	})
	client, service := newStreamService(t, mock, 5*time.Second)
	defer client.Close()
	service.PollInterval = 20 * time.Millisecond

	var partials []string
	text, _, _, err := service.SendStream(context.Background(), "hello", "", false, func(partial string) {
		partials = append(partials, partial)
	})
	if err != nil {
		t.Fatalf("SendStream: %v", err)
	}
	if text != "Authoritative final" {
		t.Fatalf("final reply = %q, want polling history text", text)
	}
	if len(partials) == 0 {
		t.Fatal("onPartial never called")
	}
	if partials[len(partials)-1] != "Authoritative final" {
		t.Fatalf("last partial = %q, partials = %q", partials[len(partials)-1], partials)
	}
	sawLive := false
	sawSubscribeFinal := false
	for _, partial := range partials {
		if partial == "WRONG" || partial == "WRONG2" {
			t.Fatalf("filtered subscribe event leaked into partials: %q", partials)
		}
		if partial == "Live partial" {
			sawLive = true
		}
		if partial == "Subscribe final" {
			sawSubscribeFinal = true
		}
	}
	if !sawLive || !sawSubscribeFinal {
		t.Fatalf("subscribe partials missing: %q", partials)
	}
}

func TestSendStreamSubscribeFailureFallsBackToPolling(t *testing.T) {
	for _, status := range []int{401, 500} {
		t.Run(fmt.Sprintf("status_%d", status), func(t *testing.T) {
			mock := startStreamMock(t, streamMockOptions{
				SubscribeStatus: status,
				HistoryFinal:    "Fallback answer",
			})
			client, service := newStreamService(t, mock, 5*time.Second)
			defer client.Close()

			var partials []string
			text, _, _, err := service.SendStream(context.Background(), "hello", "", false, func(partial string) {
				partials = append(partials, partial)
			})
			if err != nil {
				t.Fatalf("SendStream: %v", err)
			}
			if text != "Fallback answer" {
				t.Fatalf("reply = %q", text)
			}
			if len(partials) == 0 || partials[len(partials)-1] != "Fallback answer" {
				t.Fatalf("polling partials = %q", partials)
			}
		})
	}
}

func oldRepeatedExchange() []any {
	return []any{
		map[string]any{"message_id": "user-old", "event_name": "message.user", "display_text": "same question"},
		map[string]any{"message_id": "assistant-old", "event_name": "message.assistant", "display_text": "old answer"},
	}
}

func TestSendStreamMissingAckIDNeverReturnsOldRepeatedReply(t *testing.T) {
	cases := []struct {
		name         string
		configure    func(*streamMockOptions)
		quickAckWait time.Duration
	}{
		{
			name: "ack_without_message_id",
			configure: func(options *streamMockOptions) {
				options.AckNoID = true
			},
		},
		{
			name: "ack_soft_reset",
			configure: func(options *streamMockOptions) {
				options.AckReset = true
			},
		},
		{
			name: "quick_ack_expired",
			configure: func(options *streamMockOptions) {
				options.AckDelay = 150 * time.Millisecond
			},
			quickAckWait: 20 * time.Millisecond,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			options := streamMockOptions{
				History: func(int, string) []any { return oldRepeatedExchange() },
			}
			tc.configure(&options)
			mock := startStreamMock(t, options)
			client, service := newStreamService(t, mock, 300*time.Millisecond)
			defer client.Close()
			service.PollInterval = 20 * time.Millisecond
			if tc.quickAckWait > 0 {
				service.QuickAckWait = tc.quickAckWait
			}

			var partials []string
			text, _, _, err := service.SendStream(context.Background(), "same question", "", false, func(partial string) {
				partials = append(partials, partial)
			})
			if err == nil || !strings.Contains(err.Error(), "did not answer") {
				t.Fatalf("SendStream = %q, %v; want timeout, never old answer", text, err)
			}
			if text == "old answer" {
				t.Fatal("repeated prompt returned the old reply")
			}
			for _, partial := range partials {
				if partial == "old answer" {
					t.Fatalf("old reply leaked into partials: %q", partials)
				}
			}
		})
	}
}

func TestSendStreamNewRepeatedPromptReturnsNewReply(t *testing.T) {
	mock := startStreamMock(t, streamMockOptions{
		AckNoID: true,
		History: func(_ int, prompt string) []any {
			events := oldRepeatedExchange()
			if prompt == "same question" {
				events = append(events,
					map[string]any{"message_id": "user-new", "event_name": "message.user", "display_text": "same question"},
					map[string]any{"message_id": "assistant-new", "event_name": "message.assistant", "display_text": "new answer"},
				)
			}
			return events
		},
	})
	client, service := newStreamService(t, mock, 3*time.Second)
	defer client.Close()
	service.PollInterval = 20 * time.Millisecond

	text, replyID, _, err := service.SendStream(context.Background(), "same question", "", false, nil)
	if err != nil {
		t.Fatalf("SendStream: %v", err)
	}
	if text != "new answer" || replyID != "assistant-new" {
		t.Fatalf("reply = %q id=%q, want new answer/assistant-new", text, replyID)
	}
}

func TestSendStreamPartialMatchesTrimmedFinalReply(t *testing.T) {
	mock := startStreamMock(t, streamMockOptions{
		HistoryFinal:      "  Trimmed final \n",
		SubscribeAfterAck: true,
		Subscribe: func(sessionID string, send func(string)) {
			send(fmt.Sprintf(`{"type":"event","event":"delta.text_append","payload":{"session_id":%q,"message_id":"assistant-msg-a1","reply_to_message_id":"user-1","text":"\n  Trimmed "}}`+"\n", sessionID))
		},
	})
	client, service := newStreamService(t, mock, 3*time.Second)
	defer client.Close()
	service.PollInterval = 20 * time.Millisecond

	var partials []string
	text, _, _, err := service.SendStream(context.Background(), "hello", "", false, func(partial string) {
		partials = append(partials, partial)
	})
	if err != nil {
		t.Fatalf("SendStream: %v", err)
	}
	if text != "Trimmed final" {
		t.Fatalf("final = %q", text)
	}
	for _, partial := range partials {
		if partial != strings.TrimSpace(partial) {
			t.Fatalf("partial was not trimmed: %q", partials)
		}
	}
	if len(partials) == 0 || partials[len(partials)-1] != text {
		t.Fatalf("partials = %q, final = %q", partials, text)
	}
}
