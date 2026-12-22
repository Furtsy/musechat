package hatch

import (
	"time"

	"github.com/gorilla/websocket"

	"github.com/Furtsy/musechat/internal/noise"
)

// websocketConn returns a non-nil placeholder for tests that only compare
// connection identity and never read or write the socket.
func websocketConn() *websocket.Conn {
	return &websocket.Conn{}
}

// newCipherState returns a non-nil state for ready() checks; tests that need
// real encryption use noise.NewCipherState instead.
func newCipherState() *noise.CipherState {
	return &noise.CipherState{}
}

// startStream registers a pending request whose timer fails it after timeout.
func (c *Client) startStream(method, path string, timeout time.Duration) (streamID, chunkID uint64, p *pending, err error) {
	return c.startStreamWithCallback(method, path, timeout, nil, 0)
}
