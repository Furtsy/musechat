package hatch

import (
	"fmt"
	"net/http"
	"time"

	"github.com/gorilla/websocket"

	"github.com/Furtsy/musechat/internal/proto"
)

// handleTransport decrypts one WebSocket message, reassembles chunked
// messages and routes the resulting service frame to its pending request.
func (c *Client) handleTransport(conn *websocket.Conn, data []byte) {
	frame, total, ok := c.readTransportFrame(conn, data)
	if !ok {
		return
	}
	message, complete, dropped := c.addChunk(conn, frame, total)
	if dropped != "" {
		c.log(dropped, "verbose")
	}
	if !complete {
		return
	}
	serviceFrame, ok := c.decodeServiceFrame(message)
	if !ok {
		return
	}
	c.dispatchFrame(serviceFrame)
}

// readTransportFrame decrypts and validates one transport frame. It returns
// the frame and its chunk count, or false when the frame must be ignored.
func (c *Client) readTransportFrame(conn *websocket.Conn, data []byte) (proto.NoiseTransportFrame, uint32, bool) {
	c.mu.Lock()
	if c.conn != conn {
		c.mu.Unlock()
		return proto.NoiseTransportFrame{}, 0, false
	}
	recv := c.recv
	c.mu.Unlock()
	if recv == nil {
		return proto.NoiseTransportFrame{}, 0, false
	}
	plaintext, err := recv.Decrypt(nil, data)
	if err != nil {
		c.closeWithReasonFor(conn, "Noise transport decryption failed")
		return proto.NoiseTransportFrame{}, 0, false
	}
	if len(plaintext) == 0 {
		return proto.NoiseTransportFrame{}, 0, false
	}
	frame, err := proto.DecodeNoiseTransportFrame(plaintext)
	if err != nil {
		c.log(fmt.Sprintf("Malformed transport frame: %v", err), "verbose")
		return proto.NoiseTransportFrame{}, 0, false
	}
	total := frame.TotalChunks
	if total == 0 {
		total = 1
	}
	if total > maxChunks || frame.ChunkIndex >= total || len(frame.Payload) > maxFrameBytes {
		c.log(fmt.Sprintf("Ignoring invalid transport chunk %d/%d", frame.ChunkID, total), "verbose")
		return proto.NoiseTransportFrame{}, 0, false
	}
	return frame, total, true
}

// decodeServiceFrame unwraps a reassembled message into its service frame.
func (c *Client) decodeServiceFrame(message []byte) (proto.ServiceFrame, bool) {
	serviceResponse, err := proto.DecodeServiceResponse(message)
	if err != nil {
		c.log(fmt.Sprintf("Could not decode a service response: %v", err), "verbose")
		return proto.ServiceFrame{}, false
	}
	serviceFrame, err := proto.DecodeServiceFrame(serviceResponse.Payload)
	if err != nil {
		c.log(fmt.Sprintf("Could not decode a service frame: %v", err), "verbose")
		return proto.ServiceFrame{}, false
	}
	return serviceFrame, true
}

// addChunk stores one chunk within the reassembly budgets. It returns the full
// message once every chunk has arrived, and a log line when it discards data.
func (c *Client) addChunk(conn *websocket.Conn, frame proto.NoiseTransportFrame, total uint32) (message []byte, complete bool, dropped string) {
	now := time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conn != conn || c.closed {
		return nil, false, ""
	}
	c.dropStaleInflightLocked(now)
	entry := c.inflight[frame.ChunkID]
	if entry == nil {
		entry = c.startInflightLocked(frame, total, now)
	} else if entry.total != total {
		c.dropInflightLocked(frame.ChunkID)
		return nil, false, fmt.Sprintf("Inconsistent chunk count for %d; discarding it", frame.ChunkID)
	}
	entry.updated = now
	if _, exists := entry.parts[frame.ChunkIndex]; !exists {
		part := append([]byte(nil), frame.Payload...)
		entry.parts[frame.ChunkIndex] = part
		entry.size += len(part)
		c.inflightBytes += len(part)
	}
	if entry.size > maxMessageBytes || c.inflightBytes > maxInflightBytes {
		c.dropInflightLocked(frame.ChunkID)
		return nil, false, fmt.Sprintf("Chunk %d exceeded the reassembly budget", frame.ChunkID)
	}
	if uint32(len(entry.parts)) < entry.total {
		return nil, false, ""
	}
	c.dropInflightLocked(frame.ChunkID)
	message, dropped = joinChunks(frame.ChunkID, entry)
	return message, dropped == "", dropped
}

func (c *Client) dropStaleInflightLocked(now time.Time) {
	for chunkID, entry := range c.inflight {
		if now.Sub(entry.updated) > maxChunkAge {
			c.dropInflightLocked(chunkID)
		}
	}
}

// startInflightLocked registers a new message, evicting others to stay within
// the reassembly budgets.
func (c *Client) startInflightLocked(frame proto.NoiseTransportFrame, total uint32, now time.Time) *inflight {
	for len(c.inflight) >= maxInflight {
		c.dropAnyInflightLocked()
	}
	for c.inflightBytes+len(frame.Payload) > maxInflightBytes && len(c.inflight) > 0 {
		c.dropAnyInflightLocked()
	}
	entry := &inflight{parts: make(map[uint32][]byte), total: total, updated: now}
	c.inflight[frame.ChunkID] = entry
	return entry
}

// joinChunks concatenates the parts of a complete message in index order. It
// returns a log line instead when a part is missing.
func joinChunks(chunkID uint64, entry *inflight) ([]byte, string) {
	message := make([]byte, 0, entry.size)
	for index := uint32(0); index < entry.total; index++ {
		part, ok := entry.parts[index]
		if !ok {
			return nil, fmt.Sprintf("Chunk %d is missing index %d", chunkID, index)
		}
		message = append(message, part...)
	}
	return message, ""
}

func (c *Client) dropInflightLocked(chunkID uint64) {
	if entry, ok := c.inflight[chunkID]; ok {
		c.inflightBytes -= entry.size
		delete(c.inflight, chunkID)
	}
}

func (c *Client) dropAnyInflightLocked() {
	for chunkID := range c.inflight {
		c.dropInflightLocked(chunkID)
		return
	}
}

func (c *Client) dispatchFrame(frame proto.ServiceFrame) {
	var (
		chunk     []byte
		callback  func([]byte)
		finish    bool
		finishErr error
		abort     bool
		service   uint64
	)

	c.mu.Lock()
	p := c.pending[frame.StreamID]
	if p == nil {
		c.mu.Unlock()
		c.log(fmt.Sprintf("Ignoring a frame for unknown stream %d", frame.StreamID), "verbose")
		return
	}
	service = p.service
	switch {
	case frame.Reset != nil:
		finish = true
		finishErr = fmt.Errorf("Muse reset the stream (%d): %s", frame.Reset.Code, frame.Reset.Reason) //nolint:staticcheck // Muse is a product name
	case frame.Response != nil:
		p.status = int(frame.Response.Status)
		p.headers = frame.Response.Headers
		chunk, callback, finish, finishErr = c.prepareBodyLocked(p, frame.Response.Body, frame.Response.EndBody)
		abort = finish && finishErr != nil
	case frame.BodyChunk != nil:
		if p.status == 0 {
			p.status = http.StatusOK
		}
		chunk, callback, finish, finishErr = c.prepareBodyLocked(p, frame.BodyChunk.Data, frame.BodyChunk.EndBody)
		abort = finish && finishErr != nil
	}
	c.mu.Unlock()

	// Callbacks run outside c.mu so consumers never block the transport lock,
	// and before the request is finished so an EndBody chunk is still delivered.
	if callback != nil {
		p.deliver(chunk)
	}
	if finish {
		if abort {
			// A client-side overflow aborts an active stream, so tell the
			// server to stop it. A server Reset already ended the stream.
			c.cancelStream(frame.StreamID, service, finishErr)
		} else {
			c.finishStream(frame.StreamID, finishErr)
		}
	}
}

// prepareBodyLocked appends one body slice and reports the callback to run
// once the client lock is released.
func (c *Client) prepareBodyLocked(p *pending, body []byte, end bool) (chunk []byte, callback func([]byte), finish bool, err error) {
	if len(body) > 0 {
		if !p.append(body) {
			return nil, nil, true, fmt.Errorf("Muse response exceeded %d bytes", maxResponseBytes) //nolint:staticcheck // Muse is a product name
		}
		chunk = body
		callback = p.onBody
	}
	if end {
		return chunk, callback, true, nil
	}
	return chunk, callback, false, nil
}
