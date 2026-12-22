package proto

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"
)

func TestHeaderRoundTrip(t *testing.T) {
	raw := EncodeHeader(Header{Key: "x-request-id", Value: "abc"})
	got := DecodeHeader(raw)
	if got.Key != "x-request-id" || got.Value != "abc" {
		t.Fatalf("header = %#v", got)
	}
}

func TestApplicationRequestRoundTrip(t *testing.T) {
	want := ApplicationRequest{
		Verb: "POST",
		Path: "/chat/stream?x=1",
		Headers: []Header{
			{Key: "x-request-id", Value: "abc"},
			{Key: "content-type", Value: "application/json"},
		},
		Body:    []byte(`{"message":"hi"}`),
		EndBody: true,
	}
	raw := EncodeApplicationRequest(want)
	got, err := DecodeApplicationRequest(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got.Verb != want.Verb || got.Path != want.Path || !got.EndBody {
		t.Fatalf("request = %#v", got)
	}
	if len(got.Headers) != 2 || got.Headers[0].Key != "x-request-id" {
		t.Fatalf("headers = %#v", got.Headers)
	}
	if !bytes.Equal(got.Body, want.Body) {
		t.Fatalf("body = %q", got.Body)
	}
}

func TestResponseBodyAndReset(t *testing.T) {
	raw := EncodeApplicationResponse(ApplicationResponse{
		Status:  200,
		Headers: []Header{{Key: "content-type", Value: "application/json"}},
		Body:    []byte(`{"ok":true}`),
		EndBody: true,
	})
	got, err := DecodeApplicationResponse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != 200 || !got.EndBody || string(got.Body) != `{"ok":true}` {
		t.Fatalf("response = %#v", got)
	}

	resetRaw := EncodeReset(Reset{Code: 3, Reason: "busy"})
	reset, err := DecodeReset(resetRaw)
	if err != nil {
		t.Fatal(err)
	}
	if reset.Code != 3 || reset.Reason != "busy" {
		t.Fatalf("reset = %#v", reset)
	}
}

func TestServiceFrameRoundTrip(t *testing.T) {
	requestBytes := EncodeApplicationRequest(ApplicationRequest{Verb: "GET", Path: "/model", EndBody: true})
	frameBytes := EncodeServiceFrameRequest(7, requestBytes)
	frame, err := DecodeServiceFrame(frameBytes)
	if err != nil {
		t.Fatal(err)
	}
	if frame.StreamID != 7 || !bytes.Equal(frame.Request, requestBytes) {
		t.Fatalf("frame = %#v", frame)
	}

	responseBytes := EncodeApplicationResponse(ApplicationResponse{Status: 200, Body: []byte("ok"), EndBody: true})
	frameBytes = EncodeServiceFrameResponse(8, responseBytes)
	frame, err = DecodeServiceFrame(frameBytes)
	if err != nil {
		t.Fatal(err)
	}
	if frame.StreamID != 8 || frame.Response == nil || string(frame.Response.Body) != "ok" {
		t.Fatalf("response frame = %#v", frame)
	}
}

func TestNoiseTransportFrameLargePayload(t *testing.T) {
	payload := bytes.Repeat([]byte("a"), 100_000)
	want := NoiseTransportFrame{ChunkID: 42, ChunkIndex: 2, TotalChunks: 4, Payload: payload}
	got, err := DecodeNoiseTransportFrame(EncodeNoiseTransportFrame(want))
	if err != nil {
		t.Fatal(err)
	}
	if got.ChunkID != 42 || got.ChunkIndex != 2 || got.TotalChunks != 4 {
		t.Fatalf("frame = %#v", got)
	}
	if !bytes.Equal(got.Payload, payload) {
		t.Fatalf("payload length = %d", len(got.Payload))
	}
}

func TestUnknownFieldIsSkipped(t *testing.T) {
	base := EncodeServiceRequest(ServiceRequest{Service: 0, Payload: []byte("payload")})
	extra := append([]byte(nil), base...)
	extra = append(extra, tag(99, wireBytes)...)
	extra = append(extra, binary.AppendUvarint(nil, 5)...)
	extra = append(extra, []byte("hello")...)
	got, err := DecodeServiceRequest(extra)
	if err != nil {
		t.Fatal(err)
	}
	if string(got.Payload) != "payload" {
		t.Fatalf("payload = %q", got.Payload)
	}
}

func TestTruncatedFixed32IsRejected(t *testing.T) {
	raw := append(tag(1, wireFixed32), 0x01, 0x02)
	if _, err := DecodeServiceRequest(raw); err == nil || !strings.Contains(err.Error(), "fixed32") {
		t.Fatalf("error = %v", err)
	}
}

func TestVarintOverflowIsRejected(t *testing.T) {
	raw := []byte{0x08}
	for i := 0; i < 9; i++ {
		raw = append(raw, 0x80)
	}
	raw = append(raw, 0x02)
	if _, err := DecodeServiceRequest(raw); err == nil || !strings.Contains(err.Error(), "overflow") {
		t.Fatalf("error = %v", err)
	}
}

func TestMalformedHeaderIsRejected(t *testing.T) {
	badHeader := append(tag(1, wireBytes), 0x05, 'a')
	raw := append(tag(3, wireBytes), byte(len(badHeader)))
	raw = append(raw, badHeader...)
	if _, err := DecodeApplicationRequest(raw); err == nil {
		t.Fatal("request with a malformed header was accepted")
	}
	raw[0] = tag(2, wireBytes)[0]
	if _, err := DecodeApplicationResponse(raw); err == nil {
		t.Fatal("response with a malformed header was accepted")
	}
	if got := DecodeHeader(badHeader); got != (Header{}) {
		t.Fatalf("DecodeHeader = %#v, want zero value", got)
	}
}

func TestEncodersMatchFieldLayout(t *testing.T) {
	got := EncodeApplicationRequest(ApplicationRequest{
		Verb:    "GET",
		Headers: []Header{{Key: "k", Value: "v"}},
		EndBody: true,
	})
	want := []byte{0x0a, 3, 'G', 'E', 'T', 0x1a, 6, 0x0a, 1, 'k', 0x12, 1, 'v', 0x28, 1}
	if !bytes.Equal(got, want) {
		t.Fatalf("encoded = %x, want %x", got, want)
	}
}
