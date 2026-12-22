package openaiserver

import (
	"errors"
	"net/http"
	"strings"
)

// isAnthropicPath reports whether the request targets an Anthropic-compatible
// endpoint and therefore expects Anthropic error envelopes.
func isAnthropicPath(path string) bool {
	return path == "/v1/messages" || strings.HasPrefix(path, "/v1/messages/")
}

// anthropicErrorTypeForStatus maps an HTTP status to the Anthropic error type
// clients expect in the error envelope.
func anthropicErrorTypeForStatus(status int) string {
	switch status {
	case http.StatusUnauthorized:
		return "authentication_error"
	case http.StatusForbidden:
		return "permission_error"
	case http.StatusNotFound:
		return "not_found_error"
	case http.StatusRequestEntityTooLarge:
		return "request_too_large"
	case http.StatusTooManyRequests:
		return "rate_limit_error"
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		return "invalid_request_error"
	case 529:
		return "overloaded_error"
	}
	if status >= 500 {
		return "api_error"
	}
	return "invalid_request_error"
}

// writeRouteError writes an error in the envelope native to the endpoint that
// was called: Anthropic routes get the Anthropic error object, while
// OpenAI/Responses routes keep the existing OpenAI error object.
func writeRouteError(w http.ResponseWriter, r *http.Request, status int, errType, code, message string) {
	if isAnthropicPath(r.URL.Path) {
		writeAnthropicError(w, status, anthropicErrorTypeForStatus(status), message)
		return
	}
	writeError(w, status, errType, code, message)
}

// writeRouteBodyError writes malformed or oversized body errors in the
// envelope native to the called endpoint.
func writeRouteBodyError(w http.ResponseWriter, r *http.Request, err error) {
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) {
		writeRouteError(w, r, http.StatusRequestEntityTooLarge, "invalid_request_error", "body_too_large", "Request body exceeds 1 MiB.")
		return
	}
	writeRouteError(w, r, http.StatusBadRequest, "invalid_request_error", "invalid_json", "Request body is not valid JSON.")
}
