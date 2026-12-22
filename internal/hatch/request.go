package hatch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Furtsy/musechat/internal/id"
	"github.com/Furtsy/musechat/internal/proto"
	"github.com/Furtsy/musechat/internal/textutil"
)

const (
	httpErrorDetailLimit = 400
	nonJSONDetailLimit   = 200
)

type pending struct {
	done    chan outcome
	body    []byte
	status  int
	headers []proto.Header
	size    int
	service uint64
	timer   *time.Timer
	onBody  func([]byte)

	cbMu     sync.Mutex
	finished bool
}

// deliver invokes the incremental body callback for one chunk. It is called
// without c.mu held so callbacks may call back into the client. The finished
// flag keeps a cancelled request from receiving later chunks.
func (p *pending) deliver(chunk []byte) {
	if p.onBody == nil || len(chunk) == 0 {
		return
	}
	p.cbMu.Lock()
	if p.finished {
		p.cbMu.Unlock()
		return
	}
	callback := p.onBody
	copied := append([]byte(nil), chunk...)
	p.cbMu.Unlock()
	callback(copied)
}

func (p *pending) markFinished() {
	p.cbMu.Lock()
	p.finished = true
	p.cbMu.Unlock()
}

type outcome struct {
	response *Response
	err      error
}

// Response is a fully accumulated application response.
type Response struct {
	Status  int
	Headers []proto.Header
	Body    []byte
	Text    string
	JSON    any
}

// RequestContext is Request with cancellation support.
func (c *Client) RequestContext(ctx context.Context, method, path string, body any, headers map[string]string, service uint64, timeout time.Duration) (*Response, error) {
	return c.requestContext(ctx, method, path, body, nil, headers, service, timeout, nil)
}

// StreamOptions configures StreamRequestContext.
type StreamOptions struct {
	Headers map[string]string
	Service uint64
	Timeout time.Duration
	// OnBody receives every non-empty response body chunk, in order, as it
	// arrives. The bytes are a private copy and may be kept by the callback.
	// It runs on the transport reader goroutine and must not block.
	OnBody func([]byte)
}

// StreamRequestContext is a streaming request. body is sent verbatim as the
// application request body (nil or empty sends no body). OnBody observes body
// chunks before EndBody; when OnBody is set the final Response carries status
// and headers but body bytes are not retained in memory. The maxResponseBytes
// cap still applies to the total streamed bytes.
func (c *Client) StreamRequestContext(ctx context.Context, method, path string, body []byte, opts StreamOptions) (Response, error) {
	response, err := c.requestContext(ctx, method, path, nil, body, opts.Headers, opts.Service, opts.Timeout, opts.OnBody)
	if err != nil {
		return Response{}, err
	}
	if response == nil {
		return Response{}, nil
	}
	return *response, nil
}

func (c *Client) requestContext(ctx context.Context, method, path string, body any, rawBody []byte, headers map[string]string, service uint64, timeout time.Duration, onBody func([]byte)) (*Response, error) {
	if timeout <= 0 {
		timeout = c.timeout
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := c.ensureConnected(ctx); err != nil {
		return nil, err
	}
	// Cancelled while connecting: never transmit the prompt.
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	requestBytes, err := encodeRequestBody(method, path, body, rawBody, headers)
	if err != nil {
		return nil, err
	}
	streamID, chunkID, p, err := c.startStreamWithCallback(method, path, timeout, onBody, service)
	if err != nil {
		return nil, err
	}

	serviceFrame := proto.EncodeServiceFrameRequest(streamID, requestBytes)
	serviceRequest := proto.EncodeServiceRequest(proto.ServiceRequest{Service: service, Payload: serviceFrame})
	chunks := splitChunks(serviceRequest, maxChunkPayload)
	for index, chunk := range chunks {
		envelope := proto.EncodeNoiseTransportFrame(proto.NoiseTransportFrame{
			ChunkID:     chunkID,
			ChunkIndex:  uint32(index),
			TotalChunks: uint32(len(chunks)),
			Payload:     chunk,
		})
		if err := c.sendEncrypted(envelope); err != nil {
			c.finishStream(streamID, err)
			break
		}
	}
	select {
	case res := <-p.done:
		return res.response, res.err
	case <-ctx.Done():
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			// A local deadline (for example the acknowledgment context) ends
			// waiting for this response; it must not cancel a live turn on the
			// server the way an explicit user cancellation does.
			c.finishStream(streamID, ctx.Err())
			return nil, ctx.Err()
		}
		c.cancelStream(streamID, service, ctx.Err())
		return nil, ctx.Err()
	}
}

func encodeRequest(method, path string, body any, headers map[string]string) ([]byte, error) {
	var bodyBytes []byte
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("encode request: %w", err)
		}
		bodyBytes = encoded
	}
	return encodeRawRequest(method, path, bodyBytes, headers), nil
}

func encodeRequestBody(method, path string, body any, rawBody []byte, headers map[string]string) ([]byte, error) {
	if rawBody != nil {
		return encodeRawRequest(method, path, rawBody, headers), nil
	}
	return encodeRequest(method, path, body, headers)
}

func encodeRawRequest(method, path string, bodyBytes []byte, headers map[string]string) []byte {
	headerList := []proto.Header{{Key: "x-request-id", Value: id.New()}}
	if len(bodyBytes) > 0 {
		headerList = append(headerList, proto.Header{Key: "content-type", Value: "application/json"})
	}
	for key, value := range headers {
		headerList = append(headerList, proto.Header{Key: key, Value: value})
	}
	return proto.EncodeApplicationRequest(proto.ApplicationRequest{
		Verb:    method,
		Path:    path,
		Headers: headerList,
		Body:    bodyBytes,
		EndBody: true,
	})
}

// startStreamWithCallback registers a pending request whose timer fails it after
// timeout.
func (c *Client) startStreamWithCallback(method, path string, timeout time.Duration, onBody func([]byte), service uint64) (streamID, chunkID uint64, p *pending, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.ready() {
		return 0, 0, nil, errors.New("Muse connection is not ready") //nolint:staticcheck // Muse is a product name
	}
	streamID = c.nextID
	c.nextID++
	chunkID = c.nextChunk
	c.nextChunk++
	p = &pending{done: make(chan outcome, 1), onBody: onBody, service: service}
	c.pending[streamID] = p
	timeoutErr := &TimeoutError{Message: fmt.Sprintf("Muse did not answer %s %s within %d ms", method, path, timeout.Milliseconds())}
	p.timer = time.AfterFunc(timeout, func() {
		c.cancelStream(streamID, service, timeoutErr)
	})
	return streamID, chunkID, p, nil
}

func (c *Client) ensureConnected(ctx context.Context) error {
	c.mu.Lock()
	if c.userClosed {
		c.mu.Unlock()
		return errors.New("Muse connection is closed") //nolint:staticcheck // Muse is a product name
	}
	ready := c.ready()
	c.mu.Unlock()
	if ready {
		return nil
	}
	return c.ConnectContext(ctx)
}

// ready reports whether the transport is usable. The caller holds c.mu.
func (c *Client) ready() bool {
	return !c.closed && c.conn != nil && c.send != nil
}

func (p *pending) append(payload []byte) bool {
	if p.size+len(payload) > maxResponseBytes {
		return false
	}
	if p.onBody == nil {
		p.body = append(p.body, payload...)
	}
	p.size += len(payload)
	return true
}

func (c *Client) finishLocked(streamID uint64, err error) {
	p := c.pending[streamID]
	if p == nil {
		return
	}
	delete(c.pending, streamID)
	if p.timer != nil {
		p.timer.Stop()
	}
	p.markFinished()
	if err != nil {
		p.done <- outcome{err: err}
		return
	}
	status := p.status
	if status == 0 {
		status = http.StatusOK
	}
	text := string(p.body)
	var parsed any
	if strings.TrimSpace(text) != "" {
		_ = json.Unmarshal(p.body, &parsed)
	}
	p.done <- outcome{response: &Response{
		Status:  status,
		Headers: p.headers,
		Body:    p.body,
		Text:    text,
		JSON:    parsed,
	}}
}

func (c *Client) finishStream(streamID uint64, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.finishLocked(streamID, err)
}

// cancelStream fails a pending request and sends the protocol reset frame so
// the server stops producing events for a stream the caller abandoned. Streams
// such as /chat/subscribe live until reset or socket close; without this an
// abandoned subscription would keep streaming into a removed stream ID.
func (c *Client) cancelStream(streamID, service uint64, err error) {
	frame := proto.EncodeServiceFrameReset(streamID, proto.Reset{Code: 1})
	payload := proto.EncodeServiceRequest(proto.ServiceRequest{Service: service, Payload: frame})
	c.mu.Lock()
	if _, ok := c.pending[streamID]; !ok {
		c.mu.Unlock()
		return
	}
	c.finishLocked(streamID, err)
	if !c.ready() {
		c.mu.Unlock()
		return
	}
	chunkID := c.nextChunk
	c.nextChunk++
	c.mu.Unlock()
	envelope := proto.EncodeNoiseTransportFrame(proto.NoiseTransportFrame{
		ChunkID:     chunkID,
		ChunkIndex:  0,
		TotalChunks: 1,
		Payload:     payload,
	})
	// The cancellation path must return immediately; the reset is best effort
	// and sendEncrypted serialises with other writers.
	go func() { _ = c.sendEncrypted(envelope) }()
}

func failPending(streams map[uint64]*pending, err error) {
	for streamID, p := range streams {
		delete(streams, streamID)
		if p.timer != nil {
			p.timer.Stop()
		}
		p.markFinished()
		p.done <- outcome{err: err}
	}
}

func splitChunks(payload []byte, size int) [][]byte {
	if len(payload) == 0 {
		return [][]byte{{}}
	}
	var chunks [][]byte
	for offset := 0; offset < len(payload); offset += size {
		chunks = append(chunks, payload[offset:min(offset+size, len(payload))])
	}
	return chunks
}

// JSONRequestContext is JSONRequest with cancellation support.
func (c *Client) JSONRequestContext(ctx context.Context, method, path string, body any, timeout time.Duration) (any, error) {
	response, err := c.RequestContext(ctx, method, path, body, nil, 0, timeout)
	if err != nil {
		return nil, err
	}
	if response.Status < http.StatusOK || response.Status >= http.StatusMultipleChoices {
		return nil, &HTTPError{Status: response.Status, Method: method, Path: path, Detail: shortDetail(response.Text, httpErrorDetailLimit)}
	}
	if response.JSON == nil && strings.TrimSpace(response.Text) != "" {
		return nil, fmt.Errorf("%s %s returned a non-JSON response: %s", method, path, shortDetail(response.Text, nonJSONDetailLimit))
	}
	return response.JSON, nil
}

func shortDetail(value string, limit int) string {
	runes := []rune(textutil.Safe(value))
	if len(runes) > limit {
		runes = runes[:limit]
	}
	return string(runes)
}

// HTTPError is returned for non-2xx Hatch responses.
type HTTPError struct {
	Status int
	Method string
	Path   string
	Detail string
}

func (e *HTTPError) Error() string {
	if e.Detail == "" {
		return fmt.Sprintf("%s %s failed with HTTP %d", e.Method, e.Path, e.Status)
	}
	return fmt.Sprintf("%s %s failed with HTTP %d: %s", e.Method, e.Path, e.Status, e.Detail)
}

// TimeoutError reports that Muse did not answer in time. Timeout() lets callers
// classify it together with net and context deadline errors.
type TimeoutError struct{ Message string }

func (e *TimeoutError) Error() string { return e.Message }

// Timeout implements the interface net.Error uses for deadline errors.
func (e *TimeoutError) Timeout() bool { return true }

// IsAuth reports whether err means the saved session is missing or rejected.
func IsAuth(err error) bool {
	if errors.Is(err, ErrSessionInvalid) || errors.Is(err, ErrNotLoggedIn) {
		return true
	}
	var httpErr *HTTPError
	return errors.As(err, &httpErr) && IsAuthRejected(httpErr.Status)
}
