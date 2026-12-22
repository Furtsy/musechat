package hatch

import (
	"strings"
	"testing"
	"time"

	"github.com/Furtsy/musechat/internal/proto"
)

func TestDispatchFrameStreamsBodyCallbackBeforeEnd(t *testing.T) {
	client := New(nil, nil, 0, nil)
	var chunks []string
	done := make(chan outcome, 1)
	p := &pending{
		done: done,
		onBody: func(data []byte) {
			// Callbacks must run outside c.mu: Connected takes the same lock.
			_ = client.Connected()
			chunks = append(chunks, string(data))
		},
	}
	client.pending[20] = p

	client.dispatchFrame(proto.ServiceFrame{StreamID: 20, Response: &proto.ApplicationResponse{
		Status:  200,
		Body:    []byte("first "),
		EndBody: false,
	}})
	select {
	case res := <-done:
		t.Fatalf("EndBody=false finished the request: %#v", res)
	default:
	}
	if len(chunks) != 1 || chunks[0] != "first " {
		t.Fatalf("chunks after response = %q", chunks)
	}

	client.dispatchFrame(proto.ServiceFrame{
		StreamID:  20,
		BodyChunk: &proto.BodyChunk{Data: []byte("second"), EndBody: false},
	})
	if len(chunks) != 2 || chunks[1] != "second" {
		t.Fatalf("chunks after body chunk = %q", chunks)
	}

	client.dispatchFrame(proto.ServiceFrame{
		StreamID:  20,
		BodyChunk: &proto.BodyChunk{Data: []byte(" third"), EndBody: true},
	})
	if len(chunks) != 3 || chunks[2] != " third" {
		t.Fatalf("final chunk callback missing or out of order: %q", chunks)
	}
	res := <-done
	if res.err != nil || res.response == nil {
		t.Fatalf("result = %#v", res)
	}
	if len(res.response.Body) != 0 || res.response.Status != 200 {
		t.Fatalf("streamed response should not retain body: %#v", res.response)
	}
}

func TestDispatchFrameCallbackCopiesBytes(t *testing.T) {
	client := New(nil, nil, 0, nil)
	received := make(chan []byte, 1)
	p := &pending{
		done:   make(chan outcome, 1),
		onBody: func(data []byte) { received <- data },
	}
	client.pending[21] = p
	body := []byte("original")
	client.dispatchFrame(proto.ServiceFrame{StreamID: 21, BodyChunk: &proto.BodyChunk{Data: body, EndBody: false}})
	copy(body, "MUTATED!")
	got := <-received
	if string(got) != "original" {
		t.Fatalf("callback saw mutated buffer %q", got)
	}
	// Streaming requests hand bytes to the callback without retaining them in
	// the pending request or final response.
	client.dispatchFrame(proto.ServiceFrame{StreamID: 21, BodyChunk: &proto.BodyChunk{EndBody: true}})
	res := <-p.done
	if res.err != nil || len(res.response.Body) != 0 || len(p.body) != 0 {
		t.Fatalf("response = %#v pending body = %q", res, p.body)
	}
}

func TestDispatchFrameOmitsEmptyChunksAndOversizeFails(t *testing.T) {
	client := New(nil, nil, 0, nil)
	calls := 0
	p := &pending{
		done:   make(chan outcome, 1),
		onBody: func([]byte) { calls++ },
	}
	client.pending[22] = p
	client.dispatchFrame(proto.ServiceFrame{StreamID: 22, BodyChunk: &proto.BodyChunk{EndBody: false}})
	if calls != 0 {
		t.Fatalf("empty chunk invoked callback %d times", calls)
	}

	large := &pending{
		done:   make(chan outcome, 1),
		size:   maxResponseBytes,
		onBody: func([]byte) { calls++ },
		status: 200,
	}
	client.pending[23] = large
	client.dispatchFrame(proto.ServiceFrame{StreamID: 23, BodyChunk: &proto.BodyChunk{Data: []byte("x"), EndBody: true}})
	res := <-large.done
	if res.err == nil {
		t.Fatal("oversized response succeeded")
	}
	if calls != 0 {
		t.Fatalf("callback ran for rejected chunk: %d", calls)
	}
}

func TestStreamCallbackStopsAfterFinish(t *testing.T) {
	client := New(nil, nil, 0, nil)
	calls := 0
	p := &pending{
		done:   make(chan outcome, 1),
		onBody: func([]byte) { calls++ },
	}
	client.pending[24] = p
	client.dispatchFrame(proto.ServiceFrame{StreamID: 24, BodyChunk: &proto.BodyChunk{Data: []byte("a")}})
	if calls != 1 {
		t.Fatalf("calls before finish = %d", calls)
	}
	client.finishStream(24, nil)
	<-p.done

	// A stale chunk for a removed stream is ignored, and the finished pending
	// request refuses a direct delivery too.
	client.dispatchFrame(proto.ServiceFrame{StreamID: 24, BodyChunk: &proto.BodyChunk{Data: []byte("b")}})
	p.deliver([]byte("c"))
	if calls != 1 {
		t.Fatalf("callback ran after finish: %d", calls)
	}
}

func TestStreamOptionsRequestBytesAreVerbatim(t *testing.T) {
	raw := []byte(`{"session_id":"s1"}`)
	data, err := encodeRequestBody("POST", "/chat/subscribe", nil, raw, map[string]string{"X-Test": "1"})
	if err != nil {
		t.Fatal(err)
	}
	request, err := proto.DecodeApplicationRequest(data)
	if err != nil {
		t.Fatal(err)
	}
	if string(request.Body) != string(raw) || request.Path != "/chat/subscribe" {
		t.Fatalf("request = %#v body=%q", request, request.Body)
	}
	headers := map[string]string{}
	for _, h := range request.Headers {
		headers[h.Key] = h.Value
	}
	if headers["content-type"] != "application/json" || headers["X-Test"] != "1" || headers["x-request-id"] == "" {
		t.Fatalf("headers = %v", headers)
	}
	// nil raw body uses the JSON-encoded body path.
	encoded, err := encodeRequestBody("POST", "/x", map[string]string{"a": "b"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	request, err = proto.DecodeApplicationRequest(encoded)
	if err != nil || string(request.Body) != `{"a":"b"}` {
		t.Fatalf("encoded body = %q, err = %v", request.Body, err)
	}
}

func TestPendingDeliverOrderAndQuickTimeoutSmoke(t *testing.T) {
	client := New(nil, nil, 0, nil)
	got := make(chan string, 3)
	p := &pending{done: make(chan outcome, 1), onBody: func(data []byte) { got <- string(data) }}
	client.pending[25] = p
	client.dispatchFrame(proto.ServiceFrame{StreamID: 25, BodyChunk: &proto.BodyChunk{Data: []byte("1")}})
	client.dispatchFrame(proto.ServiceFrame{StreamID: 25, BodyChunk: &proto.BodyChunk{Data: []byte("2"), EndBody: true}})
	select {
	case v := <-got:
		if v != "1" {
			t.Fatalf("first = %q", v)
		}
	case <-time.After(time.Second):
		t.Fatal("callback timed out")
	}
	if v := <-got; v != "2" {
		t.Fatalf("second = %q", v)
	}
	if res := <-p.done; res.err != nil || len(res.response.Body) != 0 {
		t.Fatalf("result = %#v", res)
	}
}

func TestStreamingResponseDoesNotRetainBodyButEnforcesLimit(t *testing.T) {
	client := New(nil, nil, 0, nil)
	var chunks []string
	p := &pending{
		done:    make(chan outcome, 1),
		service: 9,
		onBody:  func(data []byte) { chunks = append(chunks, string(data)) },
	}
	client.pending[30] = p
	client.dispatchFrame(proto.ServiceFrame{StreamID: 30, BodyChunk: &proto.BodyChunk{Data: []byte("alpha")}})
	client.dispatchFrame(proto.ServiceFrame{StreamID: 30, BodyChunk: &proto.BodyChunk{Data: []byte("beta"), EndBody: true}})
	if got := strings.Join(chunks, ","); got != "alpha,beta" {
		t.Fatalf("callback chunks = %q", got)
	}
	res := <-p.done
	if res.err != nil || res.response.Status != 200 {
		t.Fatalf("result = %#v", res)
	}
	if len(res.response.Body) != 0 || res.response.Text != "" || len(p.body) != 0 {
		t.Fatalf("streaming retained body: response=%#v pending=%q", res.response, p.body)
	}
	if p.size != len("alphabeta") {
		t.Fatalf("streamed size = %d, want %d", p.size, len("alphabeta"))
	}

	overflow := &pending{
		done:    make(chan outcome, 1),
		service: 9,
		size:    maxResponseBytes,
		onBody:  func([]byte) { t.Fatal("overflow chunk reached callback") },
	}
	client.pending[31] = overflow
	client.dispatchFrame(proto.ServiceFrame{StreamID: 31, BodyChunk: &proto.BodyChunk{Data: []byte("x"), EndBody: true}})
	overflowResult := <-overflow.done
	if overflowResult.err == nil || !strings.Contains(overflowResult.err.Error(), "exceeded") {
		t.Fatalf("overflow error = %v", overflowResult.err)
	}
	if len(overflow.body) != 0 {
		t.Fatalf("overflow retained body %q", overflow.body)
	}
}
