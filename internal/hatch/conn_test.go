package hatch

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/Furtsy/musechat/internal/httpx"
	"github.com/Furtsy/musechat/internal/noise"
	"github.com/Furtsy/musechat/internal/proto"
)

func TestConnectNoiseRequestResponse(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	serverErrors := make(chan error, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			serverErrors <- err
			return
		}
		defer func() { _ = conn.Close() }()
		responder, err := noise.NewResponder()
		if err != nil {
			serverErrors <- err
			return
		}
		kind, message, err := conn.ReadMessage()
		if err != nil || kind != websocket.BinaryMessage {
			serverErrors <- errors.New("did not receive binary Noise message 1")
			return
		}
		if _, err = responder.ReadMessage1(message); err != nil {
			serverErrors <- err
			return
		}
		message2, err := responder.WriteMessage2(nil)
		if err != nil {
			serverErrors <- err
			return
		}
		if err = conn.WriteMessage(websocket.BinaryMessage, message2); err != nil {
			serverErrors <- err
			return
		}
		_, message3, err := conn.ReadMessage()
		if err != nil {
			serverErrors <- err
			return
		}
		result, err := responder.ReadMessage3(message3)
		if err != nil {
			serverErrors <- err
			return
		}
		_, emptyFrame, err := conn.ReadMessage()
		if err != nil {
			serverErrors <- err
			return
		}
		plain, err := result.Recv.Decrypt(nil, emptyFrame)
		if err != nil || len(plain) != 0 {
			serverErrors <- errors.New("client did not send the empty transport confirmation")
			return
		}
		_, requestFrame, err := conn.ReadMessage()
		if err != nil {
			serverErrors <- err
			return
		}
		requestPlain, err := result.Recv.Decrypt(nil, requestFrame)
		if err != nil {
			serverErrors <- err
			return
		}
		transport, err := proto.DecodeNoiseTransportFrame(requestPlain)
		if err != nil {
			serverErrors <- err
			return
		}
		request, err := proto.DecodeServiceRequest(transport.Payload)
		if err != nil {
			serverErrors <- err
			return
		}
		serviceFrame, err := proto.DecodeServiceFrame(request.Payload)
		if err != nil {
			serverErrors <- err
			return
		}
		service, err := proto.DecodeApplicationRequest(serviceFrame.Request)
		if err != nil || service.Path != "/v1/chats" {
			serverErrors <- errors.New("unexpected application request")
			return
		}
		if err = conn.WriteMessage(websocket.TextMessage, []byte("ignored")); err != nil {
			serverErrors <- err
			return
		}
		malformed, err := result.Send.Encrypt(nil, []byte{0xff})
		if err == nil {
			err = conn.WriteMessage(websocket.BinaryMessage, malformed)
		}
		if err != nil {
			serverErrors <- err
			return
		}
		response := proto.EncodeServiceResponse(proto.EncodeServiceFrameResponse(serviceFrame.StreamID,
			proto.EncodeApplicationResponse(proto.ApplicationResponse{Status: 200, Body: []byte(`{"ok":true}`), EndBody: true})))
		responseFrame := proto.EncodeNoiseTransportFrame(proto.NoiseTransportFrame{ChunkID: 1, Payload: response})
		ciphertext, err := result.Send.Encrypt(nil, responseFrame)
		if err == nil {
			err = conn.WriteMessage(websocket.BinaryMessage, ciphertext)
		}
		serverErrors <- err
	}))
	// httptest uses an HTTP origin; the WebSocket dialer needs its WS scheme.
	defer server.Close()

	client := NewWithURL(nil, nil, "ws"+strings.TrimPrefix(server.URL, "http")+"/", time.Second, nil)
	if err := client.Connect(); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	if !client.Connected() {
		t.Fatal("client did not become connected")
	}
	response, err := client.RequestContext(context.Background(), "GET", "/v1/chats", nil, nil, 0, time.Second)
	if err != nil {
		t.Fatalf("Request: %v", err)
	}
	if response.Status != 200 || response.Text != `{"ok":true}` {
		t.Fatalf("response = %#v", response)
	}
	select {
	case err := <-serverErrors:
		if err != nil {
			t.Fatalf("server: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("server did not finish the Noise exchange")
	}
	client.Close()
}

func TestConnectContextRejectsCanceledAndClosed(t *testing.T) {
	client := NewWithURL(nil, nil, "ws://127.0.0.1:1", time.Second, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := client.ConnectContext(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled ConnectContext error = %v", err)
	}
	client.Close()
	if err := client.ConnectContext(context.Background()); !errors.Is(err, errConnectionClosed) {
		t.Fatalf("closed ConnectContext error = %v", err)
	}
}

func TestConnectContextDialFailure(t *testing.T) {
	client := NewWithURL(nil, nil, "ws://127.0.0.1:1", time.Second, nil)
	err := client.ConnectContext(context.Background())
	if err == nil || !strings.Contains(err.Error(), "cannot open the Muse WebSocket") {
		t.Fatalf("ConnectContext error = %v", err)
	}
}

func TestDialClassifiesRejectedHandshakeAsAuth(t *testing.T) {
	for _, tc := range []struct {
		status int
		auth   bool
	}{{http.StatusUnauthorized, true}, {http.StatusForbidden, true}, {http.StatusBadGateway, false}} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "no", tc.status)
		}))
		_, err := dial(context.Background(), "ws"+strings.TrimPrefix(server.URL, "http"), nil)
		server.Close()
		if err == nil {
			t.Fatalf("status %d: dial succeeded", tc.status)
		}
		if got := IsAuth(err); got != tc.auth {
			t.Fatalf("status %d: IsAuth = %v, want %v (%v)", tc.status, got, tc.auth, err)
		}
	}
}

func TestConnectUsesConfiguredProxy(t *testing.T) {
	var connects atomic.Int32
	proxyHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodConnect && r.Host == "gateway.invalid:80" {
			connects.Add(1)
		}
		w.WriteHeader(http.StatusBadGateway)
	})
	connect := func(proxyURL string) error {
		transport, err := httpx.ProxyTransport(proxyURL)
		if err != nil {
			t.Fatal(err)
		}
		httpClient := httpx.New(nil, "")
		httpClient.Transport = transport
		return NewWithURL(nil, httpClient, "ws://gateway.invalid/v1", time.Second, nil).Connect()
	}

	plain := httptest.NewServer(proxyHandler)
	defer plain.Close()
	if err := connect(plain.URL); err == nil || connects.Load() != 1 {
		t.Fatalf("http proxy: err = %v, CONNECT requests = %d", err, connects.Load())
	}

	// The test certificate is not trusted, so a certificate error proves the
	// dialer spoke TLS to the proxy.
	secure := httptest.NewTLSServer(proxyHandler)
	defer secure.Close()
	if err := connect(secure.URL); err == nil || !strings.Contains(err.Error(), "certificate") {
		t.Fatalf("https proxy: err = %v", err)
	}
}
