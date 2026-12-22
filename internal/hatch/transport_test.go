package hatch

import (
	"strings"
	"testing"
	"time"

	"github.com/Furtsy/musechat/internal/proto"
)

func TestJoinChunks(t *testing.T) {
	entry := &inflight{
		parts: map[uint32][]byte{0: []byte("hel"), 1: []byte("lo")},
		total: 2,
		size:  5,
	}
	message, dropped := joinChunks(3, entry)
	if dropped != "" || string(message) != "hello" {
		t.Fatalf("message = %q, dropped = %q", message, dropped)
	}
	delete(entry.parts, 1)
	if message, dropped := joinChunks(3, entry); message != nil || !strings.Contains(dropped, "missing index 1") {
		t.Fatalf("missing chunk = %q, %q", message, dropped)
	}
}

func TestAddChunkReassembles(t *testing.T) {
	client := New(nil, nil, 0, nil)
	conn := websocketConn()
	client.conn = conn

	first := proto.NoiseTransportFrame{ChunkID: 3, ChunkIndex: 0, TotalChunks: 2, Payload: []byte("hel")}
	if message, complete, dropped := client.addChunk(conn, first, 2); complete || dropped != "" || message != nil {
		t.Fatalf("first chunk = %q, %v, %q", message, complete, dropped)
	}
	second := proto.NoiseTransportFrame{ChunkID: 3, ChunkIndex: 1, TotalChunks: 2, Payload: []byte("lo")}
	message, complete, dropped := client.addChunk(conn, second, 2)
	if !complete || dropped != "" || string(message) != "hello" {
		t.Fatalf("second chunk = %q, %v, %q", message, complete, dropped)
	}
	if _, ok := client.inflight[3]; ok {
		t.Fatal("completed chunk was not removed")
	}
	if client.inflightBytes != 0 {
		t.Fatalf("inflight bytes = %d", client.inflightBytes)
	}
}

func TestAddChunkIgnoresDuplicateIndex(t *testing.T) {
	client := New(nil, nil, 0, nil)
	conn := websocketConn()
	client.conn = conn
	frame := proto.NoiseTransportFrame{ChunkID: 4, ChunkIndex: 0, TotalChunks: 2, Payload: []byte("abc")}
	if _, complete, _ := client.addChunk(conn, frame, 2); complete {
		t.Fatal("one of two chunks completed the message")
	}
	if _, complete, _ := client.addChunk(conn, frame, 2); complete {
		t.Fatal("duplicate chunk completed the message")
	}
	if got := client.inflight[4].size; got != 3 {
		t.Fatalf("size = %d, want 3", got)
	}
	if client.inflightBytes != 3 {
		t.Fatalf("inflight bytes = %d", client.inflightBytes)
	}
}

func TestAddChunkRejectsInconsistentTotal(t *testing.T) {
	client := New(nil, nil, 0, nil)
	conn := websocketConn()
	client.conn = conn
	first := proto.NoiseTransportFrame{ChunkID: 5, ChunkIndex: 0, TotalChunks: 2, Payload: []byte("a")}
	if _, complete, _ := client.addChunk(conn, first, 2); complete {
		t.Fatal("one of two chunks completed the message")
	}
	second := proto.NoiseTransportFrame{ChunkID: 5, ChunkIndex: 1, TotalChunks: 3, Payload: []byte("b")}
	_, complete, dropped := client.addChunk(conn, second, 3)
	if complete || !strings.Contains(dropped, "Inconsistent chunk count") {
		t.Fatalf("complete = %v, dropped = %q", complete, dropped)
	}
	if _, ok := client.inflight[5]; ok {
		t.Fatal("inconsistent chunk was not removed")
	}
}

func TestAddChunkRejectsStaleMessage(t *testing.T) {
	client := New(nil, nil, 0, nil)
	conn := websocketConn()
	client.conn = conn
	client.inflight[6] = &inflight{
		parts:   map[uint32][]byte{0: []byte("old")},
		total:   2,
		updated: time.Now().Add(-maxChunkAge - time.Second),
		size:    3,
	}
	client.inflightBytes = 3
	frame := proto.NoiseTransportFrame{ChunkID: 7, ChunkIndex: 0, TotalChunks: 2, Payload: []byte("new")}
	if _, complete, _ := client.addChunk(conn, frame, 2); complete {
		t.Fatal("one of two chunks completed the message")
	}
	if _, ok := client.inflight[6]; ok {
		t.Fatal("stale message was not removed")
	}
	if client.inflightBytes != 3 {
		t.Fatalf("inflight bytes = %d, want 3 for the new chunk", client.inflightBytes)
	}
}

func TestStartInflightEvictsOldEntries(t *testing.T) {
	client := New(nil, nil, 0, nil)
	now := time.Now()
	for i := 0; i < maxInflight; i++ {
		client.startInflightLocked(proto.NoiseTransportFrame{ChunkID: uint64(i + 1), Payload: []byte("x")}, 2, now)
	}
	if len(client.inflight) != maxInflight {
		t.Fatalf("entries = %d, want %d", len(client.inflight), maxInflight)
	}
	client.startInflightLocked(proto.NoiseTransportFrame{ChunkID: uint64(maxInflight + 1), Payload: []byte("y")}, 2, now)
	if len(client.inflight) != maxInflight {
		t.Fatalf("entries after eviction = %d, want %d", len(client.inflight), maxInflight)
	}
	if _, ok := client.inflight[uint64(maxInflight+1)]; !ok {
		t.Fatal("newest entry was not retained")
	}
}

func TestDropInflightAdjustsBudget(t *testing.T) {
	client := New(nil, nil, 0, nil)
	client.inflight[1] = &inflight{parts: map[uint32][]byte{0: []byte("abc")}, total: 2, size: 3}
	client.inflightBytes = 3
	client.dropInflightLocked(1)
	if len(client.inflight) != 0 || client.inflightBytes != 0 {
		t.Fatalf("inflight = %d, bytes = %d", len(client.inflight), client.inflightBytes)
	}
}

func TestDispatchFrameResponse(t *testing.T) {
	client := New(nil, nil, 0, nil)
	p := &pending{done: make(chan outcome, 1)}
	client.pending[10] = p
	client.dispatchFrame(proto.ServiceFrame{
		StreamID: 10,
		Response: &proto.ApplicationResponse{
			Status:  202,
			Headers: []proto.Header{{Key: "X-Test", Value: "1"}},
			Body:    []byte("body"),
			EndBody: true,
		},
	})
	result := <-p.done
	if result.err != nil {
		t.Fatalf("dispatch error = %v", result.err)
	}
	if result.response.Status != 202 || string(result.response.Body) != "body" {
		t.Fatalf("response = %#v", result.response)
	}
	if _, ok := client.pending[10]; ok {
		t.Fatal("pending request was not removed")
	}
}

func TestDispatchFrameBodyChunks(t *testing.T) {
	client := New(nil, nil, 0, nil)
	p := &pending{done: make(chan outcome, 1)}
	client.pending[11] = p
	client.dispatchFrame(proto.ServiceFrame{StreamID: 11, BodyChunk: &proto.BodyChunk{Data: []byte("a")}})
	client.dispatchFrame(proto.ServiceFrame{StreamID: 11, BodyChunk: &proto.BodyChunk{Data: []byte("b"), EndBody: true}})
	result := <-p.done
	if result.err != nil {
		t.Fatalf("dispatch error = %v", result.err)
	}
	if result.response.Status != 200 || string(result.response.Body) != "ab" {
		t.Fatalf("response = %#v", result.response)
	}
}

func TestDispatchFrameReset(t *testing.T) {
	client := New(nil, nil, 0, nil)
	p := &pending{done: make(chan outcome, 1)}
	client.pending[12] = p
	client.dispatchFrame(proto.ServiceFrame{StreamID: 12, Reset: &proto.Reset{Code: 42, Reason: "bad request"}})
	result := <-p.done
	if result.err == nil || !strings.Contains(result.err.Error(), "42") || !strings.Contains(result.err.Error(), "bad request") {
		t.Fatalf("reset error = %v", result.err)
	}
}

func TestDispatchFrameIgnoresUnknownStream(t *testing.T) {
	client := New(nil, nil, 0, nil)
	other := &pending{done: make(chan outcome, 1)}
	client.pending[5] = other
	client.dispatchFrame(proto.ServiceFrame{StreamID: 99, Reset: &proto.Reset{Code: 1, Reason: "ignored"}})
	if client.pending[5] != other || len(client.pending) != 1 {
		t.Fatalf("a frame for an unknown stream changed the pending set: %v", client.pending)
	}
	select {
	case result := <-other.done:
		t.Fatalf("an unrelated request was completed: %#v", result)
	default:
	}
}

func TestDecodeServiceFrame(t *testing.T) {
	client := New(nil, nil, 0, nil)
	application := proto.EncodeApplicationResponse(proto.ApplicationResponse{
		Status:  200,
		Headers: []proto.Header{{Key: "X-Test", Value: "1"}},
		Body:    []byte(`{"ok":true}`),
		EndBody: true,
	})
	message := proto.EncodeServiceResponse(proto.EncodeServiceFrameResponse(21, application))
	frame, ok := client.decodeServiceFrame(message)
	if !ok {
		t.Fatal("decodeServiceFrame failed")
	}
	if frame.StreamID != 21 || frame.Response == nil || frame.Response.Status != 200 {
		t.Fatalf("frame = %#v", frame)
	}
	if _, ok := client.decodeServiceFrame([]byte{0xff}); ok {
		t.Fatal("malformed service frame was accepted")
	}
}
