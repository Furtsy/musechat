package hatch

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/Furtsy/musechat/internal/noise"
	"github.com/Furtsy/musechat/internal/proto"
)

// startResetRecorderServer runs a Noise WebSocket that records the stream id
// of each request and every Reset frame sent by the client.
func startResetRecorderServer(t *testing.T) (wsURL string, requests <-chan uint64, resets <-chan proto.ServiceFrame) {
	t.Helper()
	requestCh := make(chan uint64, 8)
	resetCh := make(chan proto.ServiceFrame, 8)
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
		if _, err = responder.ReadMessage1(message1); err != nil {
			return
		}
		message2, err := responder.WriteMessage2(nil)
		if err != nil {
			return
		}
		if err = conn.WriteMessage(websocket.BinaryMessage, message2); err != nil {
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
		chunks := map[uint64][]byte{}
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
			payload := append(chunks[transport.ChunkID], transport.Payload...)
			total := transport.TotalChunks
			if total > 1 {
				chunks[transport.ChunkID] = payload
				continue
			}
			delete(chunks, transport.ChunkID)
			service, err := proto.DecodeServiceRequest(payload)
			if err != nil {
				continue
			}
			frame, err := proto.DecodeServiceFrame(service.Payload)
			if err != nil {
				continue
			}
			if frame.Request != nil {
				select {
				case requestCh <- frame.StreamID:
				default:
				}
			}
			if frame.Reset != nil {
				select {
				case resetCh <- frame:
				default:
				}
			}
		}
	}))
	t.Cleanup(server.Close)
	return "ws" + strings.TrimPrefix(server.URL, "http") + "/", requestCh, resetCh
}

func TestRequestContextDeadlineDoesNotSendReset(t *testing.T) {
	wsURL, requests, resets := startResetRecorderServer(t)
	client := NewWithURL(nil, nil, wsURL, 2*time.Second, nil)
	if err := client.Connect(); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer client.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := client.RequestContext(ctx, "GET", "/chat/subscribe", nil, nil, 0, 5*time.Second)
		done <- err
	}()
	select {
	case <-requests:
	case <-time.After(2 * time.Second):
		t.Fatal("request did not reach server")
	}
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("error = %v, want DeadlineExceeded", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("request did not return on deadline")
	}
	select {
	case frame := <-resets:
		t.Fatalf("local deadline sent a Reset frame: %#v", frame)
	case <-time.After(250 * time.Millisecond):
	}
}

func TestRequestTimeoutsSendReset(t *testing.T) {
	wsURL, requests, resets := startResetRecorderServer(t)
	client := NewWithURL(nil, nil, wsURL, 2*time.Second, nil)
	if err := client.Connect(); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer client.Close()

	done := make(chan error, 1)
	go func() {
		_, err := client.RequestContext(context.Background(), "GET", "/chat/subscribe", nil, nil, 7, 80*time.Millisecond)
		done <- err
	}()
	var streamID uint64
	select {
	case streamID = <-requests:
	case <-time.After(2 * time.Second):
		t.Fatal("request did not reach server")
	}
	select {
	case err := <-done:
		var timeoutErr *TimeoutError
		if !errors.As(err, &timeoutErr) {
			t.Fatalf("error = %v, want TimeoutError", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out request did not return")
	}
	select {
	case frame := <-resets:
		if frame.StreamID != streamID || frame.Reset == nil || frame.Reset.Code != 1 {
			t.Fatalf("reset frame = %#v reset=%#v, want stream %d code 1", frame, frame.Reset, streamID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("server did not receive reset frame for timed out stream")
	}
}

func TestResponseOverflowSendsResetAndStreamingDoesNotRetainBody(t *testing.T) {
	wsURL, _, resets := startResetRecorderServer(t)
	client := NewWithURL(nil, nil, wsURL, 2*time.Second, nil)
	if err := client.Connect(); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer client.Close()

	var received []string
	streamID, _, p, err := client.startStreamWithCallback("GET", "/chat/subscribe", time.Minute, func(data []byte) {
		received = append(received, string(data))
	}, 3)
	if err != nil {
		t.Fatalf("startStreamWithCallback: %v", err)
	}
	client.mu.Lock()
	p.size = maxResponseBytes
	client.mu.Unlock()
	client.dispatchFrame(proto.ServiceFrame{StreamID: streamID, BodyChunk: &proto.BodyChunk{Data: []byte("x")}})

	result := <-p.done
	if result.err == nil || !strings.Contains(result.err.Error(), "exceeded") {
		t.Fatalf("overflow error = %v", result.err)
	}
	if len(received) != 0 {
		t.Fatalf("callback ran for rejected overflow chunk: %q", received)
	}
	select {
	case frame := <-resets:
		if frame.StreamID != streamID || frame.Reset == nil || frame.Reset.Code != 1 {
			t.Fatalf("reset frame = %#v reset=%#v, want stream %d code 1", frame, frame.Reset, streamID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("server did not receive reset frame for overflowed stream")
	}
}
