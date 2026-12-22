package openaiserver

import (
	"errors"
	"net/http"
)

// countTokens serves POST /v1/messages/count_tokens. It estimates tokens
// locally using the same prompt construction /v1/messages uses, including the
// emulation preamble when tools are active, and never contacts Muse.
func (s *server) countTokens(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, MaxBodyBytes)
	var req anthropicRequest
	if err := decodeBody(r.Body, &req); err != nil {
		writeRouteBodyError(w, r, err)
		return
	}
	if _, err := requestModel(req.Model); err != nil {
		writeEmulationError(w, r, "invalid_request_error", err)
		return
	}
	if err := rejectUnsupportedOptions(req.N, req.ResponseFormat, req.Stop, req.StopSequences); err != nil {
		writeEmulationError(w, r, "invalid_request_error", err)
		return
	}
	if len(req.Messages) == 0 {
		writeEmulationError(w, r, "invalid_request_error", errors.New("messages must contain at least one message"))
		return
	}
	prompt, _, err := s.anthropicPrompt(req)
	if err != nil {
		writeEmulationError(w, r, "invalid_request_error", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"input_tokens": estimateTokens(prompt)})
}
