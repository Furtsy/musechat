package hatch

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/Furtsy/musechat/internal/noise"
	"github.com/Furtsy/musechat/internal/proto"
)

// A cancelled request must not leave its stream open on the server. We open a
// real Noise WebSocket, start a request, cancel it before any response, and
// expect a Reset frame for the same stream ID to reach the server.
func TestCancelStreamSendsResetFrame(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	resetSeen := make(chan proto.ServiceFrame, 1)
	requestSeen := make(chan struct{}, 1)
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
			if total <= 1 {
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
					case requestSeen <- struct{}{}:
					default:
					}
				}
				if frame.Reset != nil {
					resetSeen <- frame
					return
				}
				continue
			}
			chunks[transport.ChunkID] = payload
		}
	}))
	defer server.Close()

	client := NewWithURL(nil, nil, "ws"+strings.TrimPrefix(server.URL, "http")+"/", 2*time.Second, nil)
	if err := client.Connect(); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer client.Close()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := client.RequestContext(ctx, "GET", "/chat/subscribe", nil, nil, 0, 5*time.Second)
		done <- err
	}()
	select {
	case <-requestSeen:
	case <-time.After(2 * time.Second):
		t.Fatal("request did not reach server")
	}
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("cancelled request returned nil error")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancelled request did not return")
	}
	select {
	case frame := <-resetSeen:
		if frame.StreamID == 0 || frame.Reset == nil || frame.Reset.Code != 1 {
			t.Fatalf("reset frame = %#v reset=%#v", frame, frame.Reset)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("server did not receive reset frame for cancelled stream")
	}
}
