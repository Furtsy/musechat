package hatch

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestNewDefaults(t *testing.T) {
	client := New(nil, nil, 0, nil)
	if client.timeout != defaultTimeout {
		t.Fatalf("timeout = %s", client.timeout)
	}
	if client.pending == nil || client.inflight == nil || client.stop == nil || client.connectSem == nil {
		t.Fatal("New left a required map or channel nil")
	}
	if client.nextID != 1 || client.nextChunk != 1 {
		t.Fatalf("ids = %d/%d", client.nextID, client.nextChunk)
	}
	if client.Connected() {
		t.Fatal("new client is connected")
	}
}

func TestNewWithURLIsFixed(t *testing.T) {
	client := NewWithURL(nil, nil, "wss://example.test/", time.Second, nil)
	if !client.fixedURL || client.wsURL != "wss://example.test/" || client.timeout != time.Second {
		t.Fatalf("client = %#v", client)
	}
}

func TestReady(t *testing.T) {
	client := New(nil, nil, 0, nil)
	if client.ready() {
		t.Fatal("zero client is ready")
	}
	client.conn = websocketConn()
	if client.ready() {
		t.Fatal("client without a cipher is ready")
	}
	client.send = newCipherState()
	if !client.ready() {
		t.Fatal("client with connection and cipher is not ready")
	}
	client.closed = true
	if client.ready() {
		t.Fatal("closed client is ready")
	}
}

func TestBeginConnectReadyReusesConnection(t *testing.T) {
	client := New(nil, nil, 0, nil)
	client.conn = websocketConn()
	client.send = newCipherState()
	_, _, ready, err := client.beginConnect()
	if err != nil || !ready {
		t.Fatalf("beginConnect = ready %v, err %v", ready, err)
	}
}

func TestBeginConnectRejectsUserClosedClient(t *testing.T) {
	client := New(nil, nil, 0, nil)
	client.userClosed = true
	if _, _, _, err := client.beginConnect(); !errors.Is(err, errConnectionClosed) {
		t.Fatalf("error = %v", err)
	}
}

func TestBeginConnectResetsDroppedConnection(t *testing.T) {
	client := New(nil, nil, 0, nil)
	oldStop := client.stop
	client.closed = true
	client.inflight[1] = &inflight{parts: map[uint32][]byte{0: []byte("x")}, total: 2, size: 1}
	client.inflightBytes = 1
	_, stop, ready, err := client.beginConnect()
	if err != nil || ready {
		t.Fatalf("beginConnect = ready %v, err %v", ready, err)
	}
	if client.closed {
		t.Fatal("closed flag was not reset")
	}
	if stop == oldStop {
		t.Fatal("stop channel was not replaced")
	}
	if len(client.inflight) != 0 || client.inflightBytes != 0 {
		t.Fatalf("inflight = %d, bytes = %d", len(client.inflight), client.inflightBytes)
	}
}

func TestCloseFailsPendingAndIsIdempotent(t *testing.T) {
	client := New(nil, nil, 0, nil)
	p := &pending{done: make(chan outcome, 1)}
	client.pending[1] = p
	client.Close()
	result := <-p.done
	if result.err == nil || !strings.Contains(result.err.Error(), "closed") {
		t.Fatalf("pending error = %v", result.err)
	}
	if !client.userClosed || !client.closed || client.Connected() {
		t.Fatal("Close left the client open")
	}
	client.Close()
}

func TestCloseWithReasonForIgnoresStaleConnection(t *testing.T) {
	client := New(nil, nil, 0, nil)
	current := websocketConn()
	client.conn = current
	client.closeWithReasonFor(websocketConn(), "stale close")
	if client.closed {
		t.Fatal("stale connection closed the current one")
	}
	if client.conn != current {
		t.Fatal("current connection was replaced")
	}
}

func TestCloseWithReasonFailsPending(t *testing.T) {
	client := New(nil, nil, 0, nil)
	p := &pending{done: make(chan outcome, 1)}
	client.pending[2] = p
	client.closeWithReason("transport failed")
	result := <-p.done
	if result.err == nil || !strings.Contains(result.err.Error(), "transport failed") {
		t.Fatalf("pending error = %v", result.err)
	}
	if !client.closed || client.conn != nil || client.send != nil || client.recv != nil {
		t.Fatal("closeWithReason left transport state behind")
	}
}

func TestSendEncryptedRequiresConnection(t *testing.T) {
	client := New(nil, nil, 0, nil)
	if err := client.sendEncrypted(nil); err == nil {
		t.Fatal("sendEncrypted accepted a disconnected client")
	}
}

func TestMessageTypeName(t *testing.T) {
	tests := map[int]string{
		1:  "text",
		2:  "binary",
		8:  "close",
		9:  "ping",
		10: "pong",
		99: "unknown",
	}
	for value, want := range tests {
		if got := messageTypeName(value); got != want {
			t.Fatalf("messageTypeName(%d) = %q, want %q", value, got, want)
		}
	}
}

func TestHandshakeDeadlineHonoursContext(t *testing.T) {
	before := time.Now()
	deadline := handshakeDeadline(context.Background())
	if deadline.Before(before.Add(handshakeTimeout-time.Second)) || deadline.After(before.Add(handshakeTimeout+time.Second)) {
		t.Fatalf("deadline = %s", deadline)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	deadline = handshakeDeadline(ctx)
	ctxDeadline, ok := ctx.Deadline()
	if !ok || !deadline.Equal(ctxDeadline) {
		t.Fatalf("deadline = %s, want %s", deadline, ctxDeadline)
	}
}

func TestWSHeaders(t *testing.T) {
	headers := wsHeaders()
	if headers.Get("Origin") != baseURL {
		t.Fatalf("Origin = %q", headers.Get("Origin"))
	}
	if headers.Get("User-Agent") == "" {
		t.Fatal("missing User-Agent")
	}
	if headers.Get("Sec-Ch-Ua-Platform") != `"Windows"` {
		t.Fatalf("platform = %q", headers.Get("Sec-Ch-Ua-Platform"))
	}
}

func TestConnectedReportsReady(t *testing.T) {
	client := New(nil, nil, 0, nil)
	if client.Connected() {
		t.Fatal("Connected() = true for a new client")
	}
	client.conn = websocketConn()
	client.send = newCipherState()
	if !client.Connected() {
		t.Fatal("Connected() = false for a ready client")
	}
}
