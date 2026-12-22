// Package hatch talks to the Muse Hatch VM over its encrypted WebSocket.
package hatch

import (
	"context"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/Furtsy/musechat/internal/httpx"
	"github.com/Furtsy/musechat/internal/noise"
	"github.com/Furtsy/musechat/internal/state"
)

const (
	baseURL          = "https://muse.ai"
	defaultWSHost    = "wss://hatch.metaaivm.com/v1/noise"
	defaultTimeout   = 90 * time.Second
	maxChunkPayload  = 48 * 1024
	maxFrameBytes    = 8 * 1024 * 1024
	maxChunks        = 256
	maxInflight      = 64
	maxMessageBytes  = 32 * 1024 * 1024
	maxInflightBytes = 128 * 1024 * 1024
	maxChunkAge      = 60 * time.Second
	maxResponseBytes = 16 * 1024 * 1024
)

// LogFunc receives a message and an optional level ("verbose").
type LogFunc func(message string, level string)

func noLog(string, string) {}

type inflight struct {
	parts   map[uint32][]byte
	total   uint32
	updated time.Time
	size    int
}

// Client multiplexes application requests over one Noise WebSocket.
type Client struct {
	state    *state.State
	http     *httpx.Client
	wsURL    string
	fixedURL bool
	timeout  time.Duration
	log      LogFunc

	connectSem    chan struct{} // 1-buffered: serialises connects, ctx-aware
	connectCancel context.CancelFunc
	mu            sync.Mutex
	writeMu       sync.Mutex
	conn          *websocket.Conn
	send          *noise.CipherState
	recv          *noise.CipherState
	pending       map[uint64]*pending
	inflight      map[uint64]*inflight
	inflightBytes int
	nextID        uint64
	nextChunk     uint64
	closed        bool
	userClosed    bool
	stop          chan struct{}
}

// New creates a client that bootstraps its URL on Connect.
func New(st *state.State, httpClient *httpx.Client, timeout time.Duration, log LogFunc) *Client {
	if log == nil {
		log = noLog
	}
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	return &Client{
		state:      st,
		http:       httpClient,
		timeout:    timeout,
		log:        log,
		pending:    make(map[uint64]*pending),
		inflight:   make(map[uint64]*inflight),
		nextID:     1,
		nextChunk:  1,
		stop:       make(chan struct{}),
		connectSem: make(chan struct{}, 1),
	}
}

// NewWithURL is used by tests and by callers that already resolved the VM.
func NewWithURL(st *state.State, httpClient *httpx.Client, wsURL string, timeout time.Duration, log LogFunc) *Client {
	client := New(st, httpClient, timeout, log)
	client.wsURL = wsURL
	client.fixedURL = true
	return client
}
