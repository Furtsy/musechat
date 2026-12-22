package mcpserver

import (
	"context"
	"io"
	"sync"
	"testing"
)

func FuzzHandleRequest(f *testing.F) {
	for _, seed := range []string{
		`{"jsonrpc":"2.0","id":1,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"muse_chats","arguments":{}}}`,
		`not json`,
		`[]`,
		`{"jsonrpc":"2.0","method":"notifications/cancelled"}`,
	} {
		f.Add([]byte(seed))
	}
	server := &Server{Backend: &fakeBackend{}}
	f.Fuzz(func(t *testing.T, line []byte) {
		var mu sync.Mutex
		calls := map[string]context.CancelFunc{}
		var pending sync.WaitGroup
		sem := make(chan struct{}, MaxInFlightCalls)
		_ = server.handleRequest(context.Background(), line, func(any) error { return nil }, &mu, calls, &pending, sem)
		pending.Wait()
		_ = io.Discard
	})
}
