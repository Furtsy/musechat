package openaiserver

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

type message struct {
	Role         string          `json:"role"`
	Content      json.RawMessage `json:"content"`
	ToolCalls    json.RawMessage `json:"tool_calls"`
	FunctionCall json.RawMessage `json:"function_call"`
	ToolCallID   string          `json:"tool_call_id"`
	Name         string          `json:"name"`
}

type chatRequest struct {
	Model          string          `json:"model"`
	Messages       []message       `json:"messages"`
	Stream         bool            `json:"stream"`
	StreamOptions  *streamOptions  `json:"stream_options"`
	Tools          json.RawMessage `json:"tools"`
	ToolChoice     json.RawMessage `json:"tool_choice"`
	Functions      json.RawMessage `json:"functions"`
	FunctionCall   json.RawMessage `json:"function_call"`
	N              json.RawMessage `json:"n"`
	ResponseFormat json.RawMessage `json:"response_format"`
	Stop           json.RawMessage `json:"stop"`
}

type streamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

// contentText returns the text of a message content value, which may be a
// plain string or an array of text parts. Non-text parts (images, audio, files,
// ...) and non-string content are refused with a clear error instead of being
// silently dropped.
func contentText(raw json.RawMessage) (string, error) {
	if len(raw) == 0 || strings.TrimSpace(string(raw)) == "null" {
		return "", nil
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text, nil
	}
	var parts []struct {
		Type string          `json:"type"`
		Text json.RawMessage `json:"text"`
	}
	if err := json.Unmarshal(raw, &parts); err != nil {
		return "", errors.New("message content must be a string or an array of text parts")
	}
	var texts []string
	for _, part := range parts {
		switch part.Type {
		case "text", "input_text", "output_text":
			var partText string
			if len(part.Text) != 0 && json.Unmarshal(part.Text, &partText) != nil {
				return "", errors.New("text content part must have string text")
			}
			if partText != "" {
				texts = append(texts, partText)
			}
		case "":
			return "", errors.New("content part is missing its type")
		default:
			return "", fmt.Errorf("content part type %q is not supported: only text content is supported", part.Type)
		}
	}
	return strings.Join(texts, "\n"), nil
}

// rejectUnsupportedOptions refuses request parameters the gateway cannot
// honor instead of silently ignoring them. Absent, null, zero/empty and
// default values stay accepted so ordinary clients keep working.
func rejectUnsupportedOptions(n, responseFormat, stop, stopSequences json.RawMessage) error {
	if present(n) {
		var count int
		if err := json.Unmarshal(n, &count); err != nil || (count != 0 && count != 1) {
			return errors.New("n other than 1 is not supported: the gateway returns a single choice")
		}
	}
	if present(responseFormat) {
		var format struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(responseFormat, &format); err != nil {
			return errors.New("response_format is not supported: only plain text output is available")
		}
		switch strings.ToLower(strings.TrimSpace(format.Type)) {
		case "", "text":
		default:
			return fmt.Errorf("response_format type %q is not supported: only plain text output is available", format.Type)
		}
	}
	if present(stop) {
		return errors.New("stop sequences are not supported")
	}
	if present(stopSequences) {
		return errors.New("stop_sequences are not supported")
	}
	return nil
}

// rejectResponsesText rejects structured-output requests in the Responses API
// text.format field while accepting the plain-text default.
func rejectResponsesText(raw json.RawMessage) error {
	if !present(raw) {
		return nil
	}
	var text struct {
		Format json.RawMessage `json:"format"`
	}
	if err := json.Unmarshal(raw, &text); err != nil {
		return errors.New("text is not supported in this form: only plain text output is available")
	}
	if !present(text.Format) {
		return nil
	}
	var format struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(text.Format, &format); err != nil {
		return errors.New("text.format is not supported: only plain text output is available")
	}
	switch strings.ToLower(strings.TrimSpace(format.Type)) {
	case "", "text":
		return nil
	default:
		return fmt.Errorf("text.format type %q is not supported: only plain text output is available", format.Type)
	}
}

// flatten turns a messages array into the single prompt Muse receives: system
// text first, then the transcript as "role: content" lines with the last user
// message at the end. A lone user message is sent verbatim. The last non-system
// message must be the user's, so a trailing assistant/tool message is refused
// instead of being reordered before the final user turn.
func flatten(messages []message) (string, error) {
	var system, transcript []string
	lastUser, lastNonSystem := -1, -1
	for index, m := range messages {
		if m.Role == "user" {
			lastUser = index
		}
		if m.Role != "system" && m.Role != "developer" {
			lastNonSystem = index
		}
	}
	if lastUser < 0 {
		return "", errors.New("messages must contain at least one user message")
	}
	if lastNonSystem != lastUser {
		return "", fmt.Errorf("the last non-system message must be from the user (message %d has role %q); trailing non-user messages are not supported", lastNonSystem+1, messages[lastNonSystem].Role)
	}
	final := ""
	for index, m := range messages {
		if present(m.ToolCalls) || present(m.FunctionCall) {
			return "", fmt.Errorf("message %d: assistant tool_calls/function_call are not supported", index+1)
		}
		raw, err := contentText(m.Content)
		if err != nil {
			return "", fmt.Errorf("message %d: %w", index+1, err)
		}
		text := strings.TrimSpace(raw)
		if index == lastUser {
			final = text
			continue
		}
		if text == "" {
			continue
		}
		switch m.Role {
		case "system", "developer":
			system = append(system, text)
		default:
			transcript = append(transcript, m.Role+": "+text)
		}
	}
	if final == "" {
		return "", errors.New("the last user message is empty")
	}
	if len(system) == 0 && len(transcript) == 0 {
		return final, nil
	}
	lines := append(append(system, transcript...), "user: "+final)
	return strings.Join(lines, "\n"), nil
}
