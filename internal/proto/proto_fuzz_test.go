package proto

import (
	"encoding/binary"
	"reflect"
	"testing"
)

// FuzzDecode feeds arbitrary untrusted bytes through every parser entry
// point. Parsers must never panic, and any message that decodes cleanly must
// survive an encode/decode round trip unchanged.
func FuzzDecode(f *testing.F) {
	seeds := [][]byte{
		nil,
		{},
		EncodeApplicationRequest(ApplicationRequest{
			Verb: "POST", Path: "/v1/chat/stream", EndBody: true,
			Headers: []Header{{Key: "Accept", Value: "text/event-stream"}, {Key: "X-Trace", Value: "abc"}},
			Body:    []byte("hello world"),
		}),
		EncodeApplicationRequest(ApplicationRequest{}),
		EncodeApplicationResponse(ApplicationResponse{
			Status:  200,
			Headers: []Header{{Key: "Content-Type", Value: "application/json"}},
			Body:    []byte(`{"ok":true}`), EndBody: true,
		}),
		EncodeApplicationResponse(ApplicationResponse{Status: -1}),
		EncodeReset(Reset{Code: 42, Reason: "overflow"}),
		encodeFuzzBodyChunk(BodyChunk{Data: []byte{0, 1, 2, 0xff}, EndBody: true}),
		EncodeServiceRequest(ServiceRequest{Service: 7, Payload: []byte("payload")}),
		EncodeServiceResponse([]byte("reply")),
		reencodeServiceFrame(ServiceFrame{
			StreamID: 3,
			Request:  EncodeApplicationRequest(ApplicationRequest{Verb: "GET", Path: "/x"}),
		}),
		reencodeServiceFrame(ServiceFrame{Response: &ApplicationResponse{Status: 500}}),
		EncodeNoiseTransportFrame(NoiseTransportFrame{ChunkID: 1, ChunkIndex: 2, TotalChunks: 3, Payload: []byte("cipher")}),
		// Adversarial wire shapes: truncated lengths, overflowing varints,
		// unsupported wire types, huge field numbers.
		{0x0a},
		{0x0a, 0x05, 0x61},
		{0x08},
		{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x01},
		{0x0f},
		{0x0d, 0x01, 0x02, 0x03},
		{0x09, 0x01, 0x02, 0x03},
		{0xf2, 0xff, 0xff, 0xff, 0x0f, 0x00},
	}
	for _, seed := range seeds {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, buf []byte) {
		// DecodeHeader never fails: malformed input yields the zero Header.
		_ = DecodeHeader(buf)

		if req, err := DecodeApplicationRequest(buf); err == nil {
			fuzzRoundTrip(t, req, EncodeApplicationRequest(req), DecodeApplicationRequest)
		}
		if resp, err := DecodeApplicationResponse(buf); err == nil {
			fuzzRoundTrip(t, resp, EncodeApplicationResponse(resp), DecodeApplicationResponse)
		}
		if chunk, err := DecodeBodyChunk(buf); err == nil {
			fuzzRoundTrip(t, chunk, encodeFuzzBodyChunk(chunk), DecodeBodyChunk)
		}
		if reset, err := DecodeReset(buf); err == nil {
			fuzzRoundTrip(t, reset, EncodeReset(reset), DecodeReset)
		}
		if svcReq, err := DecodeServiceRequest(buf); err == nil {
			fuzzRoundTrip(t, svcReq, EncodeServiceRequest(svcReq), DecodeServiceRequest)
		}
		if svcResp, err := DecodeServiceResponse(buf); err == nil {
			fuzzRoundTrip(t, svcResp, EncodeServiceResponse(svcResp.Payload), DecodeServiceResponse)
		}
		if frame, err := DecodeServiceFrame(buf); err == nil {
			fuzzRoundTrip(t, frame, reencodeServiceFrame(frame), DecodeServiceFrame)
		}
		if ntf, err := DecodeNoiseTransportFrame(buf); err == nil {
			// An explicit TotalChunks of 0 is not representable: the encoder omits
			// zero fields and the decoder defaults the absent field to 1.
			ntf.TotalChunks = max(ntf.TotalChunks, 1)
			fuzzRoundTrip(t, ntf, EncodeNoiseTransportFrame(ntf), DecodeNoiseTransportFrame)
		}
	})
}

// fuzzRoundTrip re-decodes a re-encoded message and requires the result to be
// equal to the first decode. A mismatch means the wire format loses data.
func fuzzRoundTrip[T any](t *testing.T, first T, encoded []byte, decode func([]byte) (T, error)) {
	t.Helper()
	second, err := decode(encoded)
	if err != nil {
		t.Fatalf("re-decode of re-encoded message failed: %v\nbytes: %x", err, encoded)
	}
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("round trip changed the message\n first: %#v\nsecond: %#v\nbytes: %x", first, second, encoded)
	}
}

// zeroVarintField is a present-but-zero varint field 1. Nested payloads that
// encode to zero bytes are padded with it so they stay present on the wire:
// the frame decoder only fills a nested struct when its raw bytes are
// non-empty.
var zeroVarintField = append(tag(1, wireVarint), 0x00)

// appendNested writes a length-delimited field that is always present, even
// for an empty payload.
func appendNested(dst []byte, number uint64, payload []byte) []byte {
	if len(payload) == 0 {
		payload = zeroVarintField
	}
	dst = append(dst, tag(number, wireBytes)...)
	dst = binary.AppendUvarint(dst, uint64(len(payload)))
	return append(dst, payload...)
}

// encodeFuzzBodyChunk encodes a BodyChunk the way the production encoders
// would (there is no exported EncodeBodyChunk).
func encodeFuzzBodyChunk(chunk BodyChunk) []byte {
	var out []byte
	out = appendBytesField(out, 1, chunk.Data)
	if chunk.EndBody {
		out = appendVarintField(out, 2, 1)
	}
	return out
}

// reencodeServiceFrame rebuilds the wire form of a decoded ServiceFrame,
// preserving presence of nested payloads even when they encode to nothing.
func reencodeServiceFrame(frame ServiceFrame) []byte {
	var out []byte
	out = appendVarintField(out, 1, frame.StreamID)
	out = appendBytesField(out, 2, frame.Request)
	if frame.Response != nil {
		out = appendNested(out, 3, EncodeApplicationResponse(*frame.Response))
	}
	if frame.BodyChunk != nil {
		out = appendNested(out, 4, encodeFuzzBodyChunk(*frame.BodyChunk))
	}
	if frame.Reset != nil {
		out = appendNested(out, 5, EncodeReset(*frame.Reset))
	}
	return out
}
