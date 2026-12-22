package hatch

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/Furtsy/musechat/internal/noise"
)

func TestReadDeadlineClosesSilentConnectionAndPongsKeepItAlive(t *testing.T) {
	oldWindow := readDeadlineWindow.Load()
	readDeadlineWindow.Store(int64(150 * time.Millisecond))
	defer readDeadlineWindow.Store(oldWindow)

	stopPong := make(chan struct{})
	release := make(chan struct{})
	handshakeReady := make(chan error, 1)
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			handshakeReady <- err
			return
		}
		defer func() { _ = conn.Close() }()
		responder, err := noise.NewResponder()
		if err != nil {
			handshakeReady <- err
			return
		}
		_, message1, err := conn.ReadMessage()
		if err != nil {
			handshakeReady <- err
			return
		}
		if _, err = responder.ReadMessage1(message1); err != nil {
			handshakeReady <- err
			return
		}
		message2, err := responder.WriteMessage2(nil)
		if err != nil {
			handshakeReady <- err
			return
		}
		if err = conn.WriteMessage(websocket.BinaryMessage, message2); err != nil {
			handshakeReady <- err
			return
		}
		_, message3, err := conn.ReadMessage()
		if err != nil {
			handshakeReady <- err
			return
		}
		if _, err = responder.ReadMessage3(message3); err != nil {
			handshakeReady <- err
			return
		}
		handshakeReady <- nil
		ticker := time.NewTicker(40 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stopPong:
				<-release
				return
			case <-ticker.C:
				if err := conn.WriteControl(websocket.PongMessage, []byte("p"), time.Now().Add(time.Second)); err != nil {
					return
				}
			}
		}
	}))
	defer server.Close()

	client := NewWithURL(nil, nil, "ws"+strings.TrimPrefix(server.URL, "http")+"/", 2*time.Second, nil)
	defer client.Close()
	if err := client.Connect(); err != nil {
		close(stopPong)
		close(release)
		t.Fatalf("Connect: %v", err)
	}
	if err := <-handshakeReady; err != nil {
		close(stopPong)
		close(release)
		client.Close()
		t.Fatalf("server handshake: %v", err)
	}

	// More than two read-deadline windows, kept alive only by Pongs.
	time.Sleep(320 * time.Millisecond)
	if !client.Connected() {
		client.Close()
		close(stopPong)
		close(release)
		t.Fatal("pongs did not keep the connection alive")
	}

	close(stopPong)
	deadline := time.Now().Add(time.Second)
	for client.Connected() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if client.Connected() {
		client.Close()
		close(release)
		t.Fatalf("silent connection stayed open past read deadline %s", readDeadlineWindowDuration())
	}
	client.Close()
	close(release)
}
