package hatch

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"

	"github.com/Furtsy/musechat/internal/httpx"
	"github.com/Furtsy/musechat/internal/noise"
)

const (
	handshakeTimeout  = 20 * time.Second
	writeTimeout      = 10 * time.Second
	keepaliveInterval = 30 * time.Second
	pingTimeout       = 10 * time.Second
	handshakeNonceLen = 32

	// maxWebSocketMessage bounds one encrypted frame so a hostile server cannot
	// exhaust memory before the payload checks run.
	maxWebSocketMessage = maxFrameBytes + 64*1024
)

// readDeadlineWindow is how long the socket may stay silent before the
// connection is considered half-open, in nanoseconds. It is atomic so tests
// can shorten it while reader goroutines from a closing connection may still
// touch it.
var readDeadlineWindow atomic.Int64

func init() {
	readDeadlineWindow.Store(int64(keepaliveInterval + pingTimeout))
}

func readDeadlineWindowDuration() time.Duration {
	return time.Duration(readDeadlineWindow.Load())
}

// armReadDeadline gives the socket its initial read deadline and extends it
// on every Pong. Ping/pong traffic therefore keeps a healthy connection alive
// while a silent half-open socket eventually fails the read.
func armReadDeadline(conn *websocket.Conn) error {
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(readDeadlineWindowDuration()))
	})
	return conn.SetReadDeadline(time.Now().Add(readDeadlineWindowDuration()))
}

func extendReadDeadline(conn *websocket.Conn) error {
	return conn.SetReadDeadline(time.Now().Add(readDeadlineWindowDuration()))
}

// Connect opens the WebSocket and performs the Noise handshake. A normal
// client bootstraps a fresh one-time WebSocket URL on every connect, so a
// dropped connection can be re-established without reusing expired tokens.
func (c *Client) Connect() error {
	return c.ConnectContext(context.Background())
}

// ConnectContext is Connect that gives up when ctx is done or Close is called:
// the bootstrap requests, the dial and the Noise handshake all abort promptly.
func (c *Client) ConnectContext(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case c.connectSem <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-c.connectSem }()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	c.mu.Lock()
	if c.userClosed {
		c.mu.Unlock()
		return errConnectionClosed
	}
	c.connectCancel = cancel
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.connectCancel = nil
		c.mu.Unlock()
	}()

	err := c.connect(ctx)
	if err != nil {
		if c.isUserClosed() {
			return errConnectionClosed
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
	}
	return err
}

var errConnectionClosed = errors.New("Muse connection is closed") //nolint:staticcheck // Muse is a product name

func (c *Client) isUserClosed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.userClosed
}

func (c *Client) connect(ctx context.Context) error {
	wsURL, stop, ready, err := c.beginConnect()
	if err != nil || ready {
		return err
	}
	if !c.fixedURL {
		if wsURL, err = c.bootstrapURL(ctx); err != nil {
			return err
		}
	}

	c.log("Connecting to Muse...", "")
	conn, err := dial(ctx, wsURL, c.proxy())
	if err != nil {
		return err
	}
	c.mu.Lock()
	if c.userClosed {
		c.mu.Unlock()
		_ = conn.Close()
		return errConnectionClosed
	}
	c.conn = conn
	c.mu.Unlock()

	// Closing the socket is what unblocks a handshake read or write.
	stopWatch := context.AfterFunc(ctx, func() { _ = conn.Close() })
	err = c.handshake(ctx, conn)
	if !stopWatch() && err == nil {
		err = ctx.Err()
	}
	if err != nil {
		c.closeWithReason(fmt.Sprintf("Noise handshake failed: %v", err))
		return err
	}
	if err := armReadDeadline(conn); err != nil {
		c.closeWithReason(fmt.Sprintf("WebSocket read deadline setup failed: %v", err))
		return err
	}
	c.log("Encrypted channel established.", "")
	go c.readLoop(conn)
	go c.keepalive(conn, stop)
	return nil
}

// beginConnect reports ready when a live connection already exists. After a
// drop it resets the per-connection state for the new one.
func (c *Client) beginConnect() (wsURL string, stop chan struct{}, ready bool, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.userClosed {
		return "", nil, false, errConnectionClosed
	}
	if c.ready() {
		return "", nil, true, nil
	}
	if c.closed {
		c.closed = false
		c.stop = make(chan struct{})
		c.inflight = make(map[uint64]*inflight)
		c.inflightBytes = 0
	}
	return c.wsURL, c.stop, false, nil
}

func (c *Client) bootstrapURL(ctx context.Context) (string, error) {
	info, err := BootstrapContext(ctx, c.state, c.http, c.log)
	if err != nil {
		return "", err
	}
	c.mu.Lock()
	if c.state != nil {
		c.state.VMID = info.VMID
		c.state.GatewayURL = info.GatewayURL
		c.state.AuthToken = info.AuthToken
		c.state.NotaryToken = info.NotaryToken
		c.state.Cookies = info.Cookies
	}
	c.wsURL = info.WSURL
	c.mu.Unlock()
	return info.WSURL, nil
}

type proxyFunc func(*http.Request) (*url.URL, error)

// proxy is the HTTP client's proxy setting, so the WebSocket takes the same
// route as the API requests.
func (c *Client) proxy() proxyFunc {
	if c.http != nil {
		if transport, ok := c.http.Transport.(*http.Transport); ok {
			return transport.Proxy
		}
	}
	return http.ProxyFromEnvironment
}

func dial(ctx context.Context, wsURL string, proxy proxyFunc) (*websocket.Conn, error) {
	dialer := websocket.Dialer{
		HandshakeTimeout:  handshakeTimeout,
		EnableCompression: false,
		Proxy:             proxy,
	}
	if proxy != nil {
		// gorilla only speaks plain HTTP to a proxy: for an https:// proxy, open
		// the TLS connection here and hand gorilla an http:// URL. It resolves
		// the proxy before it dials.
		tlsProxy := false
		dialer.NetDialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			if tlsProxy {
				return (&tls.Dialer{}).DialContext(ctx, network, addr)
			}
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		}
		dialer.Proxy = func(r *http.Request) (*url.URL, error) {
			proxyURL, err := proxy(r)
			if err != nil || proxyURL == nil || proxyURL.Scheme != "https" {
				return proxyURL, err
			}
			tlsProxy = true
			plain := *proxyURL
			plain.Scheme = "http"
			if plain.Port() == "" {
				plain.Host = net.JoinHostPort(plain.Hostname(), "443")
			}
			return &plain, nil
		}
	}
	conn, resp, err := dialer.DialContext(ctx, wsURL, wsHeaders()) //nolint:bodyclose // gorilla swaps the handshake body for an empty reader on success
	if err != nil {
		if resp != nil {
			// A rejected handshake with 401 or 403 means the session is no longer
			// valid; an HTTPError lets IsAuth classify it as an auth failure.
			if IsAuthRejected(resp.StatusCode) {
				return nil, &HTTPError{Status: resp.StatusCode, Method: "GET", Path: "WebSocket", Detail: err.Error()}
			}
			return nil, fmt.Errorf("cannot open the Muse WebSocket (HTTP %d): %w", resp.StatusCode, err)
		}
		return nil, fmt.Errorf("cannot open the Muse WebSocket: %w", err)
	}
	conn.SetReadLimit(maxWebSocketMessage)
	return conn, nil
}

func wsHeaders() http.Header {
	headers := http.Header{}
	headers.Set("User-Agent", httpx.UserAgent)
	headers.Set("Origin", baseURL)
	headers.Set("Sec-Ch-Ua", `"Chromium";v="153", "Google Chrome";v="153", "Not A(Brand";v="99"`)
	headers.Set("Sec-Ch-Ua-Mobile", "?0")
	headers.Set("Sec-Ch-Ua-Platform", `"Windows"`)
	return headers
}

func (c *Client) handshake(ctx context.Context, conn *websocket.Conn) error {
	initiator, err := noise.NewInitiator()
	if err != nil {
		return err
	}
	nonce := make([]byte, handshakeNonceLen)
	if _, err := rand.Read(nonce); err != nil {
		return err
	}
	// Protobuf field 1, length-delimited.
	payload := append([]byte{0x0a, handshakeNonceLen}, nonce...)
	message1, err := initiator.WriteMessage1(payload)
	if err != nil {
		return err
	}
	if err := writeHandshakeMessage(ctx, conn, message1); err != nil {
		return err
	}
	if err := conn.SetReadDeadline(handshakeDeadline(ctx)); err != nil {
		return err
	}
	messageType, message2, err := conn.ReadMessage()
	if err != nil {
		return err
	}
	if messageType != websocket.BinaryMessage {
		return fmt.Errorf("expected a binary Noise message, got %s", messageTypeName(messageType))
	}
	if _, err := initiator.ReadMessage2(message2); err != nil {
		return err
	}
	message3, finish, err := initiator.WriteMessage3(nil)
	if err != nil {
		return err
	}
	if err := writeHandshakeMessage(ctx, conn, message3); err != nil {
		return err
	}
	_ = conn.SetReadDeadline(time.Time{})
	_ = conn.SetWriteDeadline(time.Time{})

	c.mu.Lock()
	c.send = finish.Send
	c.recv = finish.Recv
	c.mu.Unlock()

	// An empty encrypted frame confirms transport mode and keeps the server
	// from treating the connection as idle.
	return c.sendEncrypted(nil)
}

// handshakeDeadline is handshakeTimeout from now, or ctx's deadline if sooner.
func handshakeDeadline(ctx context.Context) time.Time {
	deadline := time.Now().Add(handshakeTimeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		return d
	}
	return deadline
}

func writeHandshakeMessage(ctx context.Context, conn *websocket.Conn, message []byte) error {
	if err := conn.SetWriteDeadline(handshakeDeadline(ctx)); err != nil {
		return err
	}
	return conn.WriteMessage(websocket.BinaryMessage, message)
}

func messageTypeName(value int) string {
	switch value {
	case websocket.TextMessage:
		return "text"
	case websocket.BinaryMessage:
		return "binary"
	case websocket.CloseMessage:
		return "close"
	case websocket.PingMessage:
		return "ping"
	case websocket.PongMessage:
		return "pong"
	default:
		return "unknown"
	}
}

func (c *Client) readLoop(conn *websocket.Conn) {
	for {
		messageType, data, err := conn.ReadMessage()
		if err != nil {
			c.closeWithReasonFor(conn, fmt.Sprintf("WebSocket closed: %v", err))
			return
		}
		if err := extendReadDeadline(conn); err != nil {
			c.closeWithReasonFor(conn, fmt.Sprintf("WebSocket read deadline failed: %v", err))
			return
		}
		if messageType != websocket.BinaryMessage {
			c.log("Ignoring non-binary WebSocket message", "verbose")
			continue
		}
		c.handleTransport(conn, data)
	}
}

func (c *Client) keepalive(conn *websocket.Conn, stop <-chan struct{}) {
	ticker := time.NewTicker(keepaliveInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			c.writeMu.Lock()
			_ = conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(pingTimeout))
			c.writeMu.Unlock()
		case <-stop:
			return
		}
	}
}

func (c *Client) sendEncrypted(plaintext []byte) error {
	c.mu.Lock()
	send, conn, closed := c.send, c.conn, c.closed
	c.mu.Unlock()
	if closed || send == nil || conn == nil {
		return errors.New("Muse connection is not ready") //nolint:staticcheck // Muse is a product name
	}
	// Encrypt and write under the same writer lock. CipherState is not
	// thread-safe, and concurrent requests must not reuse a Noise nonce.
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	frame, err := send.Encrypt(nil, plaintext)
	if err != nil {
		c.closeWithReasonFor(conn, "Noise encryption failed")
		return err
	}
	if err := conn.SetWriteDeadline(time.Now().Add(writeTimeout)); err != nil {
		c.closeWithReasonFor(conn, "WebSocket write setup failed")
		return err
	}
	err = conn.WriteMessage(websocket.BinaryMessage, frame)
	_ = conn.SetWriteDeadline(time.Time{})
	if err != nil {
		c.closeWithReasonFor(conn, "WebSocket write failed")
	}
	return err
}

func (c *Client) closeWithReason(reason string) {
	c.closeWithReasonFor(nil, reason)
}

// closeWithReasonFor closes the connection only if match is the current one.
// A stale reader from a previous connection must not tear down a newer one.
func (c *Client) closeWithReasonFor(match *websocket.Conn, reason string) {
	c.mu.Lock()
	if c.closed || (match != nil && c.conn != match) {
		c.mu.Unlock()
		return
	}
	c.closed = true
	conn := c.conn
	c.conn = nil
	c.send = nil
	c.recv = nil
	streams := c.pending
	c.pending = make(map[uint64]*pending)
	if !c.fixedURL {
		c.wsURL = ""
	}
	select {
	case <-c.stop:
	default:
		close(c.stop)
	}
	c.mu.Unlock()
	if conn != nil {
		_ = conn.Close()
	}
	failPending(streams, errors.New(reason))
}

// Close shuts down the connection and fails pending requests. It disables
// automatic reconnects; call Connect explicitly to use the client again.
func (c *Client) Close() {
	c.mu.Lock()
	c.userClosed = true
	cancel := c.connectCancel
	c.mu.Unlock()
	if cancel != nil {
		cancel() // abort a connect in progress
	}
	c.closeWithReason("Muse connection closed")
}

// Connected reports whether the encrypted transport is ready.
func (c *Client) Connected() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ready()
}
