package openaiserver

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const maxModelLen = 128

// modelAliases are the model names /v1/models advertises. All of them, and in
// fact any other valid name a client sends, reach the single Muse backend; the
// name is only echoed back so drop-in OpenAI/Anthropic clients keep working.
var modelAliases = []string{modelID, "muse-latest", "muse-default"}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func errorBody(errType, code, message string) map[string]any {
	return map[string]any{"error": map[string]any{"message": message, "type": errType, "code": code}}
}

func writeError(w http.ResponseWriter, status int, errType, code, message string) {
	writeJSON(w, status, errorBody(errType, code, message))
}

func newID(prefix string) string {
	buf := make([]byte, 12)
	_, _ = rand.Read(buf)
	return prefix + hex.EncodeToString(buf)
}

// estimateTokens approximates the token count of text for usage reporting.
// The upstream chat protocol does not return real token counts, so this counts
// non-space runes and divides by 4 (roughly one token per four characters for
// English; closer for Turkish and other UTF-8 text than a byte count). It is an
// estimate, not a tokenizer.
func estimateTokens(text string) int {
	count := 0
	for _, r := range text {
		if !unicode.IsSpace(r) {
			count++
		}
	}
	return (count + 3) / 4
}

// chatUsage is the OpenAI chat.completion usage object built from estimates.
func chatUsage(prompt, reply string) map[string]int {
	in, out := estimateTokens(prompt), estimateTokens(reply)
	return map[string]int{"prompt_tokens": in, "completion_tokens": out, "total_tokens": in + out}
}

// requestModel resolves the model name to echo back. Empty means "muse"; any
// other name is accepted as long as it is a sane string (<=128 characters, no
// control characters), since clients often send gpt-4o or claude-* names while
// pointed at this base URL.
func requestModel(raw string) (string, error) {
	model := strings.TrimSpace(raw)
	if model == "" {
		return modelID, nil
	}
	if utf8.RuneCountInString(model) > maxModelLen {
		return "", errors.New("model name must be at most 128 characters")
	}
	if strings.IndexFunc(model, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0 {
		return "", errors.New("model name contains control characters")
	}
	return model, nil
}

// present reports whether an optional request field carries a value. Absent,
// null, empty arrays and empty objects count as not provided.
func present(raw json.RawMessage) bool {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return false
	}
	var list []json.RawMessage
	if json.Unmarshal(raw, &list) == nil && len(list) == 0 {
		return false
	}
	var object map[string]json.RawMessage
	if json.Unmarshal(raw, &object) == nil && len(object) == 0 {
		return false
	}
	var text string
	if json.Unmarshal(raw, &text) == nil && strings.TrimSpace(text) == "" {
		return false
	}
	return true
}

const unsupportedToolsMessage = "tools/function calling is not supported by this endpoint yet"

// rejectTools refuses tool fields when emulation is off, instead of dropping them.
func rejectTools(fields ...json.RawMessage) error {
	for _, field := range fields {
		if present(field) {
			return errors.New(unsupportedToolsMessage)
		}
	}
	return nil
}

func completionBody(prompt, reply, model string) map[string]any {
	return map[string]any{
		"id":      newID("chatcmpl-"),
		"object":  "chat.completion",
		"created": time.Now().Unix(),
		"model":   model,
		"choices": []map[string]any{{
			"index":         0,
			"message":       map[string]string{"role": "assistant", "content": reply},
			"finish_reason": "stop",
		}},
		"usage": chatUsage(prompt, reply),
	}
}
