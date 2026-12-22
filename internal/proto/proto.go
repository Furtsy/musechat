// Package proto implements the small protobuf wire subset used by Hatch,
// hand-written so the exact layout stays auditable.
package proto

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"math/bits"
)

const (
	wireVarint  = 0
	wireFixed64 = 1
	wireBytes   = 2
	wireFixed32 = 5
)

// Header is one application header pair.
type Header struct {
	Key   string
	Value string
}

// ApplicationRequest is a request-frame payload.
type ApplicationRequest struct {
	Verb    string
	Path    string
	Headers []Header
	Body    []byte
	EndBody bool
}

// ApplicationResponse is a response-frame payload.
type ApplicationResponse struct {
	Status  int32
	Headers []Header
	Body    []byte
	EndBody bool
}

// BodyChunk is a streamed body fragment.
type BodyChunk struct {
	Data    []byte
	EndBody bool
}

// Reset terminates a stream with an error.
type Reset struct {
	Code   uint64
	Reason string
}

// ServiceRequest wraps a service frame.
type ServiceRequest struct {
	Service uint64
	Payload []byte
}

// ServiceResponse wraps a service frame.
type ServiceResponse struct {
	Payload []byte
}

// ServiceFrame is a request, response, body chunk or reset for one stream.
type ServiceFrame struct {
	StreamID  uint64
	Request   []byte
	Response  *ApplicationResponse
	BodyChunk *BodyChunk
	Reset     *Reset
}

// NoiseTransportFrame is the chunked encrypted envelope.
type NoiseTransportFrame struct {
	ChunkID     uint64
	ChunkIndex  uint32
	TotalChunks uint32
	Payload     []byte
}

// maxFieldOverhead bounds the tag plus length prefix of one field.
const maxFieldOverhead = 11

// field is one decoded wire field. data aliases the input buffer.
type field struct {
	number uint64
	wire   int
	value  uint64
	data   []byte
}

func tag(fieldNumber uint64, wire int) []byte {
	return binary.AppendUvarint(nil, fieldNumber<<3|uint64(wire))
}

func appendVarintField(dst []byte, number, value uint64) []byte {
	if value == 0 {
		return dst
	}
	dst = binary.AppendUvarint(dst, number<<3|wireVarint)
	return binary.AppendUvarint(dst, value)
}

func appendBytesField(dst []byte, number uint64, value []byte) []byte {
	if len(value) == 0 {
		return dst
	}
	dst = binary.AppendUvarint(dst, number<<3|wireBytes)
	dst = binary.AppendUvarint(dst, uint64(len(value)))
	return append(dst, value...)
}

func appendStringField(dst []byte, number uint64, value string) []byte {
	if value == "" {
		return dst
	}
	dst = binary.AppendUvarint(dst, number<<3|wireBytes)
	dst = binary.AppendUvarint(dst, uint64(len(value)))
	return append(dst, value...)
}

// stringFieldSize is the encoded size of a string field numbered below 16.
func stringFieldSize(n int) int {
	if n == 0 {
		return 0
	}
	return 1 + (bits.Len64(uint64(n))+6)/7 + n
}

func headerSize(h Header) int {
	return stringFieldSize(len(h.Key)) + stringFieldSize(len(h.Value))
}

func appendHeader(dst []byte, h Header) []byte {
	dst = appendStringField(dst, 1, h.Key)
	return appendStringField(dst, 2, h.Value)
}

func appendHeaderField(dst []byte, number uint64, h Header) []byte {
	dst = binary.AppendUvarint(dst, number<<3|wireBytes)
	dst = binary.AppendUvarint(dst, uint64(headerSize(h)))
	return appendHeader(dst, h)
}

func headersSize(headers []Header) int {
	n := 0
	for _, h := range headers {
		n += maxFieldOverhead + headerSize(h)
	}
	return n
}

func readVarint(buf []byte, offset int) (uint64, int, error) {
	var result uint64
	var shift uint
	pos := offset
	for pos < len(buf) {
		b := buf[pos]
		pos++
		if shift >= 64 || shift == 63 && b&0x7f > 1 {
			return 0, pos, errors.New("protobuf: varint overflows uint64")
		}
		result |= uint64(b&0x7f) << shift
		if b&0x80 == 0 {
			return result, pos, nil
		}
		shift += 7
	}
	return 0, pos, errors.New("protobuf: truncated varint")
}

// nextField reads the field starting at pos and returns it with the offset
// just past it. Fixed-width fields are skipped over without being kept.
func nextField(buf []byte, pos int) (field, int, error) {
	key, pos, err := readVarint(buf, pos)
	if err != nil {
		return field{}, pos, err
	}
	f := field{number: key >> 3, wire: int(key & 7)}
	switch f.wire {
	case wireVarint:
		f.value, pos, err = readVarint(buf, pos)
		return f, pos, err
	case wireBytes:
		var length uint64
		length, pos, err = readVarint(buf, pos)
		if err != nil {
			return f, pos, err
		}
		if length > uint64(len(buf)-pos) {
			return f, pos, errors.New("protobuf: length-delimited field overruns the buffer")
		}
		end := pos + int(length)
		f.data = buf[pos:end]
		return f, end, nil
	case wireFixed32:
		if pos+4 > len(buf) {
			return f, pos, errors.New("protobuf: truncated fixed32 field")
		}
		return f, pos + 4, nil
	case wireFixed64:
		if pos+8 > len(buf) {
			return f, pos, errors.New("protobuf: truncated fixed64 field")
		}
		return f, pos + 8, nil
	default:
		return f, pos, fmt.Errorf("protobuf: unsupported wire type %d", f.wire)
	}
}

// validate checks that buf is a well-formed sequence of fields. The getters
// below assume it passed.
func validate(buf []byte) error {
	for pos := 0; pos < len(buf); {
		var err error
		if _, pos, err = nextField(buf, pos); err != nil {
			return err
		}
	}
	return nil
}

// first returns the first field with the given number in a validated buffer.
func first(buf []byte, number uint64) (field, bool) {
	for pos := 0; pos < len(buf); {
		f, next, _ := nextField(buf, pos)
		if f.number == number {
			return f, true
		}
		pos = next
	}
	return field{}, false
}

func firstVarint(buf []byte, number, fallback uint64) uint64 {
	if f, ok := first(buf, number); ok && f.wire == wireVarint {
		return f.value
	}
	return fallback
}

func firstRaw(buf []byte, number uint64) []byte {
	if f, ok := first(buf, number); ok && f.wire == wireBytes {
		return f.data
	}
	return nil
}

// firstBytes returns a copy, or nil when the field is absent or empty.
func firstBytes(buf []byte, number uint64) []byte {
	raw := firstRaw(buf, number)
	if len(raw) == 0 {
		return nil
	}
	return append([]byte(nil), raw...)
}

func firstString(buf []byte, number uint64) string { return string(firstRaw(buf, number)) }

func firstBool(buf []byte, number uint64) bool { return firstVarint(buf, number, 0) != 0 }

// headers decodes every length-delimited occurrence of field number.
func headers(buf []byte, number uint64) ([]Header, error) {
	var out []Header
	for pos := 0; pos < len(buf); {
		f, next, _ := nextField(buf, pos)
		pos = next
		if f.number != number || f.wire != wireBytes {
			continue
		}
		h, err := decodeHeader(f.data)
		if err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, nil
}

// EncodeHeader encodes a header pair.
func EncodeHeader(header Header) []byte {
	return appendHeader(make([]byte, 0, headerSize(header)), header)
}

// EncodeApplicationRequest encodes a request payload.
func EncodeApplicationRequest(request ApplicationRequest) []byte {
	size := 3*maxFieldOverhead + len(request.Verb) + len(request.Path) + len(request.Body) + headersSize(request.Headers)
	out := make([]byte, 0, size)
	out = appendStringField(out, 1, request.Verb)
	out = appendStringField(out, 2, request.Path)
	for _, header := range request.Headers {
		out = appendHeaderField(out, 3, header)
	}
	out = appendBytesField(out, 4, request.Body)
	if request.EndBody {
		out = appendVarintField(out, 5, 1)
	}
	return out
}

// EncodeApplicationResponse encodes a response payload.
func EncodeApplicationResponse(response ApplicationResponse) []byte {
	size := 3*maxFieldOverhead + len(response.Body) + headersSize(response.Headers)
	out := make([]byte, 0, size)
	out = appendVarintField(out, 1, uint64(int64(response.Status)))
	for _, header := range response.Headers {
		out = appendHeaderField(out, 2, header)
	}
	out = appendBytesField(out, 3, response.Body)
	if response.EndBody {
		out = appendVarintField(out, 4, 1)
	}
	return out
}

// EncodeReset encodes a stream reset.
func EncodeReset(reset Reset) []byte {
	out := make([]byte, 0, 2*maxFieldOverhead+len(reset.Reason))
	out = appendVarintField(out, 1, reset.Code)
	return appendStringField(out, 2, reset.Reason)
}

// EncodeServiceRequest encodes a service request envelope.
func EncodeServiceRequest(request ServiceRequest) []byte {
	out := make([]byte, 0, 2*maxFieldOverhead+len(request.Payload))
	out = appendVarintField(out, 1, request.Service)
	return appendBytesField(out, 2, request.Payload)
}

// EncodeServiceResponse encodes a service response envelope.
func EncodeServiceResponse(payload []byte) []byte {
	return appendBytesField(make([]byte, 0, maxFieldOverhead+len(payload)), 1, payload)
}

// encodeServiceFrame encodes a frame carrying payload in field number.
func encodeServiceFrame(streamID, number uint64, payload []byte) []byte {
	out := make([]byte, 0, 2*maxFieldOverhead+len(payload))
	out = appendVarintField(out, 1, streamID)
	return appendBytesField(out, number, payload)
}

func EncodeServiceFrameRequest(streamID uint64, request []byte) []byte {
	return encodeServiceFrame(streamID, 2, request)
}

func EncodeServiceFrameResponse(streamID uint64, response []byte) []byte {
	return encodeServiceFrame(streamID, 3, response)
}

// EncodeServiceFrameReset encodes a stream reset frame. Clients send this on
// a live stream when they abandon it (for example a cancelled subscription)
// so the server stops producing events for a stream nobody reads.
func EncodeServiceFrameReset(streamID uint64, reset Reset) []byte {
	return encodeServiceFrame(streamID, 5, EncodeReset(reset))
}

// EncodeNoiseTransportFrame encodes a chunked transport envelope.
func EncodeNoiseTransportFrame(frame NoiseTransportFrame) []byte {
	out := make([]byte, 0, 4*maxFieldOverhead+len(frame.Payload))
	out = appendVarintField(out, 1, frame.ChunkID)
	out = appendVarintField(out, 2, uint64(frame.ChunkIndex))
	out = appendVarintField(out, 3, uint64(frame.TotalChunks))
	return appendBytesField(out, 4, frame.Payload)
}

func decodeHeader(buf []byte) (Header, error) {
	if err := validate(buf); err != nil {
		return Header{}, err
	}
	return Header{Key: firstString(buf, 1), Value: firstString(buf, 2)}, nil
}

// DecodeHeader decodes a header pair. Malformed input yields the zero Header.
func DecodeHeader(buf []byte) Header {
	h, _ := decodeHeader(buf)
	return h
}

// DecodeApplicationRequest decodes a request payload.
func DecodeApplicationRequest(buf []byte) (ApplicationRequest, error) {
	if err := validate(buf); err != nil {
		return ApplicationRequest{}, err
	}
	hs, err := headers(buf, 3)
	if err != nil {
		return ApplicationRequest{}, err
	}
	return ApplicationRequest{
		Verb:    firstString(buf, 1),
		Path:    firstString(buf, 2),
		Headers: hs,
		Body:    firstBytes(buf, 4),
		EndBody: firstBool(buf, 5),
	}, nil
}

// DecodeApplicationResponse decodes a response payload.
func DecodeApplicationResponse(buf []byte) (ApplicationResponse, error) {
	if err := validate(buf); err != nil {
		return ApplicationResponse{}, err
	}
	hs, err := headers(buf, 2)
	if err != nil {
		return ApplicationResponse{}, err
	}
	return ApplicationResponse{
		Status:  int32(firstVarint(buf, 1, 0)),
		Headers: hs,
		Body:    firstBytes(buf, 3),
		EndBody: firstBool(buf, 4),
	}, nil
}

func DecodeBodyChunk(buf []byte) (BodyChunk, error) {
	if err := validate(buf); err != nil {
		return BodyChunk{}, err
	}
	return BodyChunk{Data: firstBytes(buf, 1), EndBody: firstBool(buf, 2)}, nil
}

func DecodeReset(buf []byte) (Reset, error) {
	if err := validate(buf); err != nil {
		return Reset{}, err
	}
	return Reset{Code: firstVarint(buf, 1, 0), Reason: firstString(buf, 2)}, nil
}

func DecodeServiceRequest(buf []byte) (ServiceRequest, error) {
	if err := validate(buf); err != nil {
		return ServiceRequest{}, err
	}
	return ServiceRequest{Service: firstVarint(buf, 1, 0), Payload: firstBytes(buf, 2)}, nil
}

func DecodeServiceResponse(buf []byte) (ServiceResponse, error) {
	if err := validate(buf); err != nil {
		return ServiceResponse{}, err
	}
	return ServiceResponse{Payload: firstBytes(buf, 1)}, nil
}

// DecodeServiceFrame decodes a multiplexed service frame.
func DecodeServiceFrame(buf []byte) (ServiceFrame, error) {
	if err := validate(buf); err != nil {
		return ServiceFrame{}, err
	}
	frame := ServiceFrame{StreamID: firstVarint(buf, 1, 0), Request: firstBytes(buf, 2)}
	if raw := firstRaw(buf, 3); len(raw) > 0 {
		response, err := DecodeApplicationResponse(raw)
		if err != nil {
			return ServiceFrame{}, err
		}
		frame.Response = &response
	}
	if raw := firstRaw(buf, 4); len(raw) > 0 {
		chunk, err := DecodeBodyChunk(raw)
		if err != nil {
			return ServiceFrame{}, err
		}
		frame.BodyChunk = &chunk
	}
	if raw := firstRaw(buf, 5); len(raw) > 0 {
		reset, err := DecodeReset(raw)
		if err != nil {
			return ServiceFrame{}, err
		}
		frame.Reset = &reset
	}
	return frame, nil
}

// DecodeNoiseTransportFrame decodes a transport envelope.
func DecodeNoiseTransportFrame(buf []byte) (NoiseTransportFrame, error) {
	if err := validate(buf); err != nil {
		return NoiseTransportFrame{}, err
	}
	index := firstVarint(buf, 2, 0)
	total := firstVarint(buf, 3, 1)
	if index > math.MaxUint32 || total > math.MaxUint32 {
		return NoiseTransportFrame{}, errors.New("protobuf: chunk index out of range")
	}
	return NoiseTransportFrame{
		ChunkID:     firstVarint(buf, 1, 0),
		ChunkIndex:  uint32(index),
		TotalChunks: uint32(total),
		Payload:     firstBytes(buf, 4),
	}, nil
}
