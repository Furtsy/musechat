package hatch

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Furtsy/musechat/internal/proto"
)

func TestEncodeRequest(t *testing.T) {
	data, err := encodeRequest("POST", "/v1/chat", map[string]string{"message": "hello"}, map[string]string{"X-Test": "1"})
	if err != nil {
		t.Fatalf("encodeRequest: %v", err)
	}
	request, err := proto.DecodeApplicationRequest(data)
	if err != nil {
		t.Fatalf("decode request: %v", err)
	}
	if request.Verb != "POST" || request.Path != "/v1/chat" {
		t.Fatalf("request = %#v", request)
	}
	if string(request.Body) != `{"message":"hello"}` {
		t.Fatalf("body = %q", request.Body)
	}
	if !request.EndBody {
		t.Fatal("EndBody = false")
	}
	headers := make(map[string]string, len(request.Headers))
	for _, header := range request.Headers {
		headers[header.Key] = header.Value
	}
	if headers["x-request-id"] == "" {
		t.Fatal("missing x-request-id")
	}
	if headers["content-type"] != "application/json" {
		t.Fatalf("content-type = %q", headers["content-type"])
	}
	if headers["X-Test"] != "1" {
		t.Fatalf("X-Test = %q", headers["X-Test"])
	}
}

func TestEncodeRequestWithoutBody(t *testing.T) {
	data, err := encodeRequest("GET", "/health", nil, nil)
	if err != nil {
		t.Fatalf("encodeRequest: %v", err)
	}
	request, err := proto.DecodeApplicationRequest(data)
	if err != nil {
		t.Fatalf("decode request: %v", err)
	}
	if len(request.Body) != 0 {
		t.Fatalf("body = %q", request.Body)
	}
	for _, header := range request.Headers {
		if header.Key == "content-type" {
			t.Fatal("GET without a body got a content-type")
		}
	}
}

func TestEncodeRequestRejectsUnmarshalableBody(t *testing.T) {
	if _, err := encodeRequest("POST", "/v1/chat", make(chan int), nil); err == nil {
		t.Fatal("expected an encoding error")
	}
}

func TestSplitChunks(t *testing.T) {
	tests := []struct {
		name    string
		payload string
		size    int
		want    []int
	}{
		{name: "empty", payload: "", size: 4, want: []int{0}},
		{name: "exact", payload: "abcd", size: 2, want: []int{2, 2}},
		{name: "remainder", payload: "abcde", size: 2, want: []int{2, 2, 1}},
		{name: "larger than payload", payload: "ab", size: 8, want: []int{2}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			chunks := splitChunks([]byte(test.payload), test.size)
			if len(chunks) != len(test.want) {
				t.Fatalf("chunks = %d, want %d", len(chunks), len(test.want))
			}
			for i, size := range test.want {
				if len(chunks[i]) != size {
					t.Fatalf("chunk %d = %d bytes, want %d", i, len(chunks[i]), size)
				}
			}
		})
	}
}

func TestShortDetail(t *testing.T) {
	if got := shortDetail("abcdef", 3); got != "abc" {
		t.Fatalf("shortDetail = %q", got)
	}
	if got := shortDetail("ééé", 2); got != "éé" {
		t.Fatalf("shortDetail split a rune: %q", got)
	}
	if got := shortDetail("a\x1b[31mb", 20); strings.ContainsRune(got, 0x1b) {
		t.Fatalf("shortDetail kept a terminal escape: %q", got)
	}
}

func TestPendingAppendEnforcesLimit(t *testing.T) {
	p := &pending{size: maxResponseBytes - 1}
	if !p.append([]byte{1}) {
		t.Fatal("append at the limit failed")
	}
	if p.append([]byte{2}) {
		t.Fatal("append over the limit succeeded")
	}
}

func TestFinishLockedBuildsResponse(t *testing.T) {
	client := New(nil, nil, 0, nil)
	p := &pending{
		done:    make(chan outcome, 1),
		status:  201,
		headers: []proto.Header{{Key: "X-Test", Value: "1"}},
		body:    []byte(`{"ok":true}`),
		size:    11,
	}
	client.pending[7] = p
	client.finishLocked(7, nil)

	result := <-p.done
	if result.err != nil {
		t.Fatalf("finishLocked error = %v", result.err)
	}
	if result.response.Status != 201 {
		t.Fatalf("status = %d", result.response.Status)
	}
	if result.response.Text != `{"ok":true}` {
		t.Fatalf("text = %q", result.response.Text)
	}
	if result.response.JSON == nil {
		t.Fatal("JSON was not parsed")
	}
	if len(result.response.Headers) != 1 || result.response.Headers[0].Key != "X-Test" {
		t.Fatalf("headers = %#v", result.response.Headers)
	}
	if _, ok := client.pending[7]; ok {
		t.Fatal("pending request was not removed")
	}
}

func TestFinishLockedDefaultsStatus(t *testing.T) {
	client := New(nil, nil, 0, nil)
	p := &pending{done: make(chan outcome, 1)}
	client.pending[1] = p
	client.finishLocked(1, nil)

	result := <-p.done
	if result.err != nil {
		t.Fatalf("finishLocked error = %v", result.err)
	}
	if result.response.Status != 200 {
		t.Fatalf("status = %d", result.response.Status)
	}
	if result.response.JSON != nil {
		t.Fatalf("empty body parsed as %#v", result.response.JSON)
	}
}

func TestFinishLockedErrorAndUnknownStream(t *testing.T) {
	client := New(nil, nil, 0, nil)
	p := &pending{done: make(chan outcome, 1)}
	client.pending[1] = p
	client.finishLocked(1, errors.New("boom"))

	result := <-p.done
	if result.err == nil || result.response != nil {
		t.Fatalf("result = %#v", result)
	}
	client.finishLocked(99, errors.New("ignored"))
}

func TestFailPending(t *testing.T) {
	first := &pending{done: make(chan outcome, 1)}
	second := &pending{done: make(chan outcome, 1)}
	requests := map[uint64]*pending{1: first, 2: second}
	failPending(requests, errors.New("closed"))

	for id, p := range map[uint64]*pending{1: first, 2: second} {
		result := <-p.done
		if result.err == nil || result.err.Error() != "closed" {
			t.Fatalf("request %d error = %v", id, result.err)
		}
	}
	if len(requests) != 0 {
		t.Fatalf("pending map has %d entries", len(requests))
	}
}

func TestStartStreamRequiresReadyConnection(t *testing.T) {
	client := New(nil, nil, 0, nil)
	if _, _, _, err := client.startStream("GET", "/v1/chats", time.Second); err == nil {
		t.Fatal("startStream accepted a disconnected client")
	}
}

func TestStartStreamRegistersPendingRequest(t *testing.T) {
	client := New(nil, nil, time.Minute, nil)
	client.conn = websocketConn()
	client.send = newCipherState()
	streamID, chunkID, p, err := client.startStream("GET", "/v1/chats", time.Minute)
	if err != nil {
		t.Fatalf("startStream: %v", err)
	}
	if streamID != 1 || chunkID != 1 {
		t.Fatalf("ids = %d/%d", streamID, chunkID)
	}
	if client.pending[streamID] != p {
		t.Fatal("pending request was not registered")
	}
	client.finishStream(streamID, nil)
	result := <-p.done
	if result.err != nil || result.response == nil || result.response.Status != 200 {
		t.Fatalf("result = %#v", result)
	}
}

func TestEnsureConnectedRejectsClosedClient(t *testing.T) {
	client := New(nil, nil, 0, nil)
	client.userClosed = true
	if err := client.ensureConnected(context.Background()); err == nil {
		t.Fatal("ensureConnected accepted a closed client")
	}
}

func TestRequestContextHonoursCancellation(t *testing.T) {
	client := New(nil, nil, 0, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.RequestContext(ctx, "GET", "/v1/chats", nil, nil, 0, time.Second); !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v", err)
	}
}
