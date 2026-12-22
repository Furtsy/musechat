package openaiserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// maxEmulatedTools caps how many tool definitions one request may carry.
	maxEmulatedTools = 64
	// maxEmulatedToolBytes caps the serialized size of all tool definitions.
	maxEmulatedToolBytes = 64 * 1024
	// maxEmulatedToolResultBytes caps each tool result in the transcript.
	maxEmulatedToolResultBytes = 32 * 1024
)

const toolProtocolPreamble = `Tool calling is emulated in plain text. To call one tool, reply with exactly one line of the form TOOLCALL:{"name":"<tool name>","arguments":{...}} and put no other text on that line. Only one tool call per reply is supported. Arguments must be a JSON object matching the tool schema. When no tool is needed, reply with plain text and no TOOLCALL line.`

const toolCallRequiredMessage = "the model reply did not contain a valid required tool call (tool_call_required)"

// toolChoiceSpec is the parsed meaning of a dialect's tool_choice value.
type toolChoiceSpec struct {
	none     bool
	auto     bool
	required bool
	name     string
}

// emulationPlan decides per request whether one-call tool emulation is active
// (tools declared and tool_choice is not "none") and carries the declared tool
// names needed to validate the model's reply.
type emulationPlan struct {
	active       bool
	names        map[string]bool
	requireCall  bool
	requiredName string
}

// resolve parses a reply as a tool call only for an active emulation request,
// and only when the parsed tool name is one of the declared tools (and matches
// a specifically required tool, if any). Anything else stays plain text.
func (p emulationPlan) resolve(reply string) (name, arguments string, input map[string]any, ok bool) {
	if !p.active {
		return "", "", nil, false
	}
	name, arguments, input, ok = parseToolCall(reply)
	if !ok {
		return "", "", nil, false
	}
	if !p.names[name] {
		return "", "", nil, false
	}
	if p.requiredName != "" && name != p.requiredName {
		return "", "", nil, false
	}
	return name, arguments, input, true
}

func writeToolCallRequired(w http.ResponseWriter, r *http.Request) {
	writeRouteError(w, r, http.StatusBadGateway, "api_error", "tool_call_required", toolCallRequiredMessage)
}

func parseToolChoiceSpec(raw json.RawMessage) toolChoiceSpec {
	if !present(raw) {
		return toolChoiceSpec{}
	}
	trimmed := strings.TrimSpace(string(raw))
	if strings.HasPrefix(trimmed, `"`) {
		var choice string
		if json.Unmarshal(raw, &choice) != nil {
			return toolChoiceSpec{}
		}
		switch strings.ToLower(strings.TrimSpace(choice)) {
		case "none":
			return toolChoiceSpec{none: true}
		case "auto":
			return toolChoiceSpec{auto: true}
		case "required":
			return toolChoiceSpec{required: true}
		}
		return toolChoiceSpec{}
	}
	if strings.HasPrefix(trimmed, "{") {
		var choice struct {
			Type     string `json:"type"`
			Name     string `json:"name"`
			Function struct {
				Name string `json:"name"`
			} `json:"function"`
		}
		if json.Unmarshal(raw, &choice) != nil {
			return toolChoiceSpec{}
		}
		name := strings.TrimSpace(choice.Name)
		if name == "" {
			name = strings.TrimSpace(choice.Function.Name)
		}
		switch strings.ToLower(strings.TrimSpace(choice.Type)) {
		case "none":
			return toolChoiceSpec{none: true}
		case "auto":
			return toolChoiceSpec{auto: true}
		case "any", "required", "tool", "function":
			return toolChoiceSpec{required: true, name: name}
		}
		if name != "" {
			return toolChoiceSpec{required: true, name: name}
		}
	}
	return toolChoiceSpec{}
}

// declaredToolNames extracts tool names from all supported definition shapes:
// OpenAI chat nests the name under function, Responses API puts it at the top
// level, legacy functions are top-level, and Anthropic uses top-level names.
func declaredToolNames(raw json.RawMessage) map[string]bool {
	names := map[string]bool{}
	if !present(raw) {
		return names
	}
	var items []struct {
		Name     string `json:"name"`
		Function struct {
			Name string `json:"name"`
		} `json:"function"`
	}
	if json.Unmarshal(raw, &items) != nil {
		return names
	}
	for _, item := range items {
		name := strings.TrimSpace(item.Name)
		if name == "" {
			name = strings.TrimSpace(item.Function.Name)
		}
		if name != "" {
			names[name] = true
		}
	}
	return names
}

func buildEmulationPlan(toolsRaw, choiceRaw json.RawMessage) emulationPlan {
	spec := parseToolChoiceSpec(choiceRaw)
	hasTools := present(toolsRaw)
	return emulationPlan{
		active:       hasTools && !spec.none,
		names:        declaredToolNames(toolsRaw),
		requireCall:  spec.required || spec.name != "",
		requiredName: spec.name,
	}
}

func chatToolsAndChoice(req chatRequest) (json.RawMessage, json.RawMessage) {
	toolsRaw := req.Tools
	if !present(toolsRaw) && present(req.Functions) {
		toolsRaw = req.Functions
	}
	choiceRaw := req.ToolChoice
	if !present(choiceRaw) && present(req.FunctionCall) {
		choiceRaw = req.FunctionCall
	}
	return toolsRaw, choiceRaw
}

func chatHasToolHistory(messages []message) bool {
	for _, m := range messages {
		role := strings.ToLower(strings.TrimSpace(m.Role))
		if role == "tool" || role == "function" || present(m.ToolCalls) || present(m.FunctionCall) {
			return true
		}
	}
	return false
}

func responsesHasToolHistory(raw json.RawMessage) bool {
	if len(raw) == 0 || strings.TrimSpace(string(raw)) == "null" {
		return false
	}
	var items []struct {
		Type         string          `json:"type"`
		Role         string          `json:"role"`
		ToolCalls    json.RawMessage `json:"tool_calls"`
		FunctionCall json.RawMessage `json:"function_call"`
	}
	if json.Unmarshal(raw, &items) != nil {
		return false
	}
	for _, item := range items {
		typ := strings.ToLower(strings.TrimSpace(item.Type))
		role := strings.ToLower(strings.TrimSpace(item.Role))
		if typ == "function_call" || typ == "function_call_output" || role == "tool" || role == "function" ||
			present(item.ToolCalls) || present(item.FunctionCall) {
			return true
		}
	}
	return false
}

func anthropicHasToolHistory(messages []message) bool {
	for _, m := range messages {
		var blocks []struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(m.Content, &blocks) != nil {
			continue
		}
		for _, block := range blocks {
			switch strings.ToLower(strings.TrimSpace(block.Type)) {
			case "tool_use", "tool_result", "thinking", "redacted_thinking":
				return true
			}
		}
	}
	return false
}

// emulationError carries the error code a dialect should report for a bad
// emulated request; tool-definition caps use unsupported_tools.
type emulationError struct {
	code    string
	message string
}

func (e *emulationError) Error() string { return e.message }

func toolCapError(message string) error {
	return &emulationError{code: "unsupported_tools", message: message}
}

// writeEmulationError answers a bad emulated request in the native envelope
// of the called endpoint. Tool cap errors keep the unsupported_tools code for
// OpenAI-shaped APIs; Anthropic receives the matching error type.
func writeEmulationError(w http.ResponseWriter, r *http.Request, defaultCode string, err error) {
	code := defaultCode
	var emuErr *emulationError
	if errors.As(err, &emuErr) && emuErr.code != "" {
		code = emuErr.code
	}
	writeRouteError(w, r, http.StatusBadRequest, "invalid_request_error", code, err.Error())
}

// emulatedToolsJSON validates the tool list caps and returns the compact JSON
// array placed in the prompt. Empty/absent tools return "".
func emulatedToolsJSON(raw json.RawMessage) (string, error) {
	if !present(raw) {
		return "", nil
	}
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return "", toolCapError("tools must be an array of tool definitions")
	}
	if len(items) > maxEmulatedTools {
		return "", toolCapError(fmt.Sprintf("too many tools: at most %d are supported", maxEmulatedTools))
	}
	var out strings.Builder
	out.WriteByte('[')
	total := 0
	for index, item := range items {
		var compact bytes.Buffer
		if err := json.Compact(&compact, item); err != nil {
			return "", toolCapError("tool definitions must be valid JSON")
		}
		total += compact.Len()
		if index > 0 {
			out.WriteByte(',')
		}
		out.Write(compact.Bytes())
	}
	out.WriteByte(']')
	if total > maxEmulatedToolBytes {
		return "", toolCapError(fmt.Sprintf("tool definitions exceed %d KiB", maxEmulatedToolBytes/1024))
	}
	return out.String(), nil
}

// toolChoiceHint turns the dialect's tool_choice value into one soft hint line
// for the prompt. Unknown shapes add no hint.
func toolChoiceHint(raw json.RawMessage) string {
	spec := parseToolChoiceSpec(raw)
	switch {
	case spec.none:
		return "none; reply with plain text and do not call any tool."
	case spec.name != "":
		return fmt.Sprintf("required; you must call the tool %q with one TOOLCALL line.", spec.name)
	case spec.required:
		return "required; you must reply with exactly one TOOLCALL line."
	case spec.auto:
		return "auto; you may call at most one tool if needed."
	}
	return ""
}

func buildEmulatedPrompt(system []string, toolDefs, hint string, transcript []string, active bool) string {
	lines := make([]string, 0, len(system)+len(transcript)+6)
	lines = append(lines, system...)
	if active {
		lines = append(lines, toolProtocolPreamble)
	}
	if toolDefs != "" {
		lines = append(lines, "Tool definitions (JSON):", toolDefs)
	}
	if hint != "" {
		lines = append(lines, "Tool choice: "+hint)
	}
	lines = append(lines, "Conversation transcript:")
	lines = append(lines, transcript...)
	return strings.Join(lines, "\n")
}

// conversationBuilder assembles the emulated transcript while tracking the
// last non-system message for the new-turn validation.
type conversationBuilder struct {
	system       []string
	transcript   []string
	callNames    map[string]string
	lastRole     string
	lastMessage  int
	lastUserText string
}

func newConversationBuilder() *conversationBuilder {
	return &conversationBuilder{callNames: map[string]string{}}
}

func (b *conversationBuilder) note(role string, index int, userText string) {
	r := strings.ToLower(strings.TrimSpace(role))
	if r == "system" || r == "developer" {
		return
	}
	b.lastRole = r
	b.lastMessage = index + 1
	if r == "user" {
		b.lastUserText = userText
	} else {
		b.lastUserText = ""
	}
}

func (b *conversationBuilder) validate() error {
	switch b.lastRole {
	case "user":
		if strings.TrimSpace(b.lastUserText) == "" {
			return errors.New("the last user message is empty")
		}
	case "tool", "function":
	default:
		if b.lastRole == "" {
			return errors.New("messages must contain at least one user or tool result message")
		}
		return fmt.Errorf("the last non-system message must be from the user or a tool result (message %d has role %q); trailing non-user messages are not supported", b.lastMessage, b.lastRole)
	}
	return nil
}

// normalizeArgumentsJSON renders tool-call arguments as a compact JSON value
// for the transcript's TOOLCALL line.
func normalizeArgumentsJSON(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return "{}"
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		inner := strings.TrimSpace(text)
		if inner == "" || inner == "null" {
			return "{}"
		}
		if json.Valid([]byte(inner)) {
			var buf bytes.Buffer
			if json.Compact(&buf, []byte(inner)) == nil {
				return buf.String()
			}
			return inner
		}
		encoded, _ := json.Marshal(text)
		return string(encoded)
	}
	var buf bytes.Buffer
	if json.Compact(&buf, raw) == nil {
		return buf.String()
	}
	encoded, _ := json.Marshal(trimmed)
	return string(encoded)
}

func toolCallLine(name string, arguments json.RawMessage) string {
	encodedName, _ := json.Marshal(name)
	return `TOOLCALL:{"name":` + string(encodedName) + `,"arguments":` + normalizeArgumentsJSON(arguments) + `}`
}

func truncateToolResult(text string) string {
	if len(text) <= maxEmulatedToolResultBytes {
		return text
	}
	cut := text[:maxEmulatedToolResultBytes]
	for len(cut) > 0 && !utf8.ValidString(cut) {
		cut = cut[:len(cut)-1]
	}
	return cut
}

var toolCallMarkerEscape = regexp.MustCompile(`(?i)TOOL_?CALL:`)

// neutralizeToolCallMarkers escapes literal TOOLCALL:/TOOL_CALL: markers in
// embedded message/tool-result content so prompt-injected transcript text
// cannot look like an emulated tool call.
func neutralizeToolCallMarkers(text string) string {
	return toolCallMarkerEscape.ReplaceAllStringFunc(text, func(match string) string {
		return match[:len(match)-1] + "_:"
	})
}

// sanitizeEmbeddedText prepares untrusted embedded content for the emulated
// transcript: line endings normalize, literal TOOLCALL markers are escaped,
// and continuation lines are indented so an embedded newline cannot forge a
// new "assistant:"/"user:" turn at column zero.
func sanitizeEmbeddedText(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	text = neutralizeToolCallMarkers(text)
	return strings.ReplaceAll(text, "\n", "\n  ")
}

func sanitizedToolResultText(text string) string {
	if trimmed := strings.TrimSpace(text); trimmed != "" {
		return sanitizeEmbeddedText(truncateToolResult(trimmed))
	}
	return ""
}

func toolResultLine(name, text string) string {
	name = sanitizeEmbeddedText(strings.TrimSpace(name))
	if name == "" {
		name = "tool"
	}
	return "tool (" + name + "): " + sanitizedToolResultText(text)
}

// appendOpenAIMessage adds one chat/responses message to the transcript.
func appendOpenAIMessage(b *conversationBuilder, index int, m message) error {
	role := strings.ToLower(strings.TrimSpace(m.Role))
	switch role {
	case "system", "developer":
		text, err := contentText(m.Content)
		if err != nil {
			return fmt.Errorf("message %d: %w", index+1, err)
		}
		if trimmed := strings.TrimSpace(text); trimmed != "" {
			b.system = append(b.system, sanitizeEmbeddedText(trimmed))
		}
		return nil
	case "user":
		text, err := contentText(m.Content)
		if err != nil {
			return fmt.Errorf("message %d: %w", index+1, err)
		}
		trimmed := strings.TrimSpace(text)
		if trimmed != "" {
			b.transcript = append(b.transcript, "user: "+sanitizeEmbeddedText(trimmed))
		}
		b.note("user", index, trimmed)
		return nil
	case "assistant":
		text, err := contentText(m.Content)
		if err != nil {
			return fmt.Errorf("message %d: %w", index+1, err)
		}
		if trimmed := strings.TrimSpace(text); trimmed != "" {
			b.transcript = append(b.transcript, "assistant: "+sanitizeEmbeddedText(trimmed))
		}
		if present(m.ToolCalls) {
			var calls []struct {
				ID       string `json:"id"`
				Function struct {
					Name      string          `json:"name"`
					Arguments json.RawMessage `json:"arguments"`
				} `json:"function"`
			}
			if err := json.Unmarshal(m.ToolCalls, &calls); err != nil {
				return fmt.Errorf("message %d: invalid tool_calls", index+1)
			}
			for _, call := range calls {
				name := strings.TrimSpace(call.Function.Name)
				if name == "" {
					return fmt.Errorf("message %d: tool call is missing its function name", index+1)
				}
				b.transcript = append(b.transcript, toolCallLine(name, call.Function.Arguments))
				if call.ID != "" {
					b.callNames[call.ID] = name
				}
			}
		}
		if present(m.FunctionCall) {
			var call struct {
				Name      string          `json:"name"`
				Arguments json.RawMessage `json:"arguments"`
			}
			if err := json.Unmarshal(m.FunctionCall, &call); err != nil {
				return fmt.Errorf("message %d: invalid function_call", index+1)
			}
			if name := strings.TrimSpace(call.Name); name != "" {
				b.transcript = append(b.transcript, toolCallLine(name, call.Arguments))
			}
		}
		b.note("assistant", index, "")
		return nil
	case "tool", "function":
		text, err := contentText(m.Content)
		if err != nil {
			return fmt.Errorf("message %d: %w", index+1, err)
		}
		name := strings.TrimSpace(m.Name)
		if name == "" && m.ToolCallID != "" {
			name = b.callNames[m.ToolCallID]
		}
		b.transcript = append(b.transcript, toolResultLine(name, text))
		b.note("tool", index, "")
		return nil
	default:
		return fmt.Errorf("message %d has unsupported role %q", index+1, m.Role)
	}
}

func chatEmulatedPrompt(req chatRequest) (string, emulationPlan, error) {
	toolsRaw, choiceRaw := chatToolsAndChoice(req)
	toolDefs, err := emulatedToolsJSON(toolsRaw)
	if err != nil {
		return "", emulationPlan{}, err
	}
	plan := buildEmulationPlan(toolsRaw, choiceRaw)
	b := newConversationBuilder()
	for index, m := range req.Messages {
		if err := appendOpenAIMessage(b, index, m); err != nil {
			return "", emulationPlan{}, err
		}
	}
	if err := b.validate(); err != nil {
		return "", emulationPlan{}, err
	}
	return buildEmulatedPrompt(b.system, toolDefs, toolChoiceHint(choiceRaw), b.transcript, plan.active), plan, nil
}

func responsesEmulatedPrompt(req responsesRequest) (string, emulationPlan, error) {
	toolDefs, err := emulatedToolsJSON(req.Tools)
	if err != nil {
		return "", emulationPlan{}, err
	}
	plan := buildEmulationPlan(req.Tools, req.ToolChoice)
	b := newConversationBuilder()
	if instructions := strings.TrimSpace(req.Instructions); instructions != "" {
		b.system = append(b.system, sanitizeEmbeddedText(instructions))
	}
	if len(req.Input) == 0 || strings.TrimSpace(string(req.Input)) == "null" {
		return "", emulationPlan{}, errors.New("input is required")
	}
	var text string
	if json.Unmarshal(req.Input, &text) == nil {
		trimmed := strings.TrimSpace(text)
		if trimmed == "" {
			return "", emulationPlan{}, errors.New("the last user message is empty")
		}
		b.transcript = append(b.transcript, "user: "+sanitizeEmbeddedText(trimmed))
		b.note("user", 0, trimmed)
		return buildEmulatedPrompt(b.system, toolDefs, toolChoiceHint(req.ToolChoice), b.transcript, plan.active), plan, nil
	}
	var items []struct {
		Type         string          `json:"type"`
		Role         string          `json:"role"`
		Content      json.RawMessage `json:"content"`
		ToolCalls    json.RawMessage `json:"tool_calls"`
		FunctionCall json.RawMessage `json:"function_call"`
		CallID       string          `json:"call_id"`
		Name         string          `json:"name"`
		Arguments    json.RawMessage `json:"arguments"`
		Output       json.RawMessage `json:"output"`
	}
	if err := json.Unmarshal(req.Input, &items); err != nil {
		return "", emulationPlan{}, errors.New("input must be a string or an array of messages")
	}
	if len(items) == 0 {
		return "", emulationPlan{}, errors.New("input must contain at least one message with a role")
	}
	for index, item := range items {
		typ := strings.ToLower(strings.TrimSpace(item.Type))
		switch typ {
		case "function_call":
			name := strings.TrimSpace(item.Name)
			if name == "" {
				return "", emulationPlan{}, fmt.Errorf("input item %d: function_call is missing its name", index+1)
			}
			b.transcript = append(b.transcript, toolCallLine(name, item.Arguments))
			if item.CallID != "" {
				b.callNames[item.CallID] = name
			}
			b.note("assistant", index, "")
		case "function_call_output":
			output, err := contentText(item.Output)
			if err != nil {
				return "", emulationPlan{}, fmt.Errorf("input item %d: %w", index+1, err)
			}
			name := b.callNames[item.CallID]
			if name == "" {
				name = "tool"
			}
			b.transcript = append(b.transcript, toolResultLine(name, output))
			b.note("tool", index, "")
		case "", "message":
			if strings.TrimSpace(item.Role) == "" {
				return "", emulationPlan{}, fmt.Errorf("input item %d type %q is not supported", index+1, item.Type)
			}
			content := item.Content
			if len(content) == 0 {
				content = json.RawMessage(`""`)
			}
			m := message{Role: item.Role, Content: content, ToolCalls: item.ToolCalls, FunctionCall: item.FunctionCall}
			if err := appendOpenAIMessage(b, index, m); err != nil {
				return "", emulationPlan{}, err
			}
		default:
			if strings.TrimSpace(item.Role) != "" {
				// OpenAI sometimes omits type on message items; keep them.
				content := item.Content
				if len(content) == 0 {
					content = json.RawMessage(`""`)
				}
				m := message{Role: item.Role, Content: content, ToolCalls: item.ToolCalls, FunctionCall: item.FunctionCall}
				if err := appendOpenAIMessage(b, index, m); err != nil {
					return "", emulationPlan{}, err
				}
				continue
			}
			return "", emulationPlan{}, fmt.Errorf("input item %d type %q is not supported", index+1, item.Type)
		}
	}
	if err := b.validate(); err != nil {
		return "", emulationPlan{}, err
	}
	return buildEmulatedPrompt(b.system, toolDefs, toolChoiceHint(req.ToolChoice), b.transcript, plan.active), plan, nil
}

func anthropicEmulatedPrompt(req anthropicRequest) (string, emulationPlan, error) {
	toolDefs, err := emulatedToolsJSON(req.Tools)
	if err != nil {
		return "", emulationPlan{}, err
	}
	plan := buildEmulationPlan(req.Tools, req.ToolChoice)
	b := newConversationBuilder()
	sysText, err := contentText(req.System)
	if err != nil {
		return "", emulationPlan{}, fmt.Errorf("system: %w", err)
	}
	if sys := strings.TrimSpace(sysText); sys != "" {
		b.system = append(b.system, sanitizeEmbeddedText(sys))
	}
	if len(req.Messages) == 0 {
		return "", emulationPlan{}, errors.New("messages must contain at least one user message")
	}
	for index, m := range req.Messages {
		role := strings.ToLower(strings.TrimSpace(m.Role))
		switch role {
		case "system", "developer":
			text, err := contentText(m.Content)
			if err != nil {
				return "", emulationPlan{}, fmt.Errorf("message %d: %w", index+1, err)
			}
			if sys := strings.TrimSpace(text); sys != "" {
				b.system = append(b.system, sanitizeEmbeddedText(sys))
			}
		case "user", "assistant":
			if err := appendAnthropicMessage(b, index, role, m.Content); err != nil {
				return "", emulationPlan{}, err
			}
		default:
			return "", emulationPlan{}, fmt.Errorf("message %d has unsupported role %q", index+1, m.Role)
		}
	}
	if err := b.validate(); err != nil {
		return "", emulationPlan{}, err
	}
	return buildEmulatedPrompt(b.system, toolDefs, toolChoiceHint(req.ToolChoice), b.transcript, plan.active), plan, nil
}

func appendAnthropicMessage(b *conversationBuilder, index int, role string, content json.RawMessage) error {
	if len(content) == 0 || strings.TrimSpace(string(content)) == "null" {
		b.note(role, index, "")
		return nil
	}
	var text string
	if json.Unmarshal(content, &text) == nil {
		trimmed := strings.TrimSpace(text)
		if trimmed != "" {
			b.transcript = append(b.transcript, role+": "+sanitizeEmbeddedText(trimmed))
		}
		b.note(role, index, trimmed)
		return nil
	}
	var blocks []struct {
		Type      string          `json:"type"`
		Text      json.RawMessage `json:"text"`
		ID        string          `json:"id"`
		Name      string          `json:"name"`
		Input     json.RawMessage `json:"input"`
		ToolUseID string          `json:"tool_use_id"`
		Content   json.RawMessage `json:"content"`
	}
	if err := json.Unmarshal(content, &blocks); err != nil {
		return fmt.Errorf("message %d: content must be a string or an array of content blocks", index+1)
	}
	hasText, hasToolResult := false, false
	lastText := ""
	for blockIndex, block := range blocks {
		typ := strings.ToLower(strings.TrimSpace(block.Type))
		switch typ {
		case "text", "input_text", "output_text":
			var part string
			if len(block.Text) != 0 && json.Unmarshal(block.Text, &part) != nil {
				return fmt.Errorf("message %d content block %d: text content part must have string text", index+1, blockIndex+1)
			}
			trimmed := strings.TrimSpace(part)
			if trimmed != "" {
				b.transcript = append(b.transcript, role+": "+sanitizeEmbeddedText(trimmed))
				hasText, lastText = true, trimmed
			}
		case "thinking", "redacted_thinking":
			// Thinking blocks carry no prompt content; accept and ignore them.
			continue
		case "tool_use":
			name := strings.TrimSpace(block.Name)
			if name == "" {
				return fmt.Errorf("message %d content block %d: tool_use is missing its name", index+1, blockIndex+1)
			}
			b.transcript = append(b.transcript, toolCallLine(name, block.Input))
			if block.ID != "" {
				b.callNames[block.ID] = name
			}
		case "tool_result":
			result, err := contentText(block.Content)
			if err != nil {
				return fmt.Errorf("message %d content block %d: %w", index+1, blockIndex+1, err)
			}
			name := b.callNames[block.ToolUseID]
			if name == "" {
				name = "tool"
			}
			b.transcript = append(b.transcript, toolResultLine(name, result))
			hasToolResult = true
		case "":
			return fmt.Errorf("message %d content block %d is missing its type", index+1, blockIndex+1)
		default:
			return fmt.Errorf("message %d content block %d: content part type %q is not supported: only text content is supported", index+1, blockIndex+1, block.Type)
		}
	}
	lastRole := role
	if role == "user" {
		switch {
		case hasText:
			lastRole = "user"
		case hasToolResult:
			lastRole = "tool"
		default:
			lastRole = "user"
		}
	}
	b.note(lastRole, index, lastText)
	return nil
}

// parseToolCall parses one emulated tool call from a model reply. To keep
// arbitrary prose or injected transcript text from being mistaken for a call,
// it only accepts a TOOLCALL:/TOOL_CALL: marker that starts the entire trimmed
// reply (optionally wrapped in a markdown code fence) or the last such marker
// at the start of a line, provided the JSON object at that marker consumes the
// rest of the reply. Pretty-printed multi-line JSON is accepted; trailing
// prose after the JSON is rejected, and a malformed last marker does not fall
// back to earlier text. Missing/null arguments normalize to a JSON object.
func parseToolCall(reply string) (name, arguments string, input map[string]any, ok bool) {
	text := stripCodeFence(strings.TrimSpace(reply))
	if text == "" {
		return "", "", nil, false
	}
	markerStart, markerLen := -1, 0
	offset := 0
	for offset <= len(text) {
		lineEnd := strings.IndexByte(text[offset:], '\n')
		var line string
		if lineEnd < 0 {
			line = text[offset:]
		} else {
			line = text[offset : offset+lineEnd]
		}
		leading := len(line) - len(strings.TrimLeft(line, " \t"))
		if n := toolCallMarkerLength(line[leading:]); n > 0 {
			markerStart, markerLen = offset+leading, n
		}
		if lineEnd < 0 {
			break
		}
		offset += lineEnd + 1
	}
	if markerStart < 0 {
		return "", "", nil, false
	}
	rest := strings.TrimSpace(text[markerStart+markerLen:])
	if rest == "" || rest[0] != '{' {
		return "", "", nil, false
	}
	var payload struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal([]byte(rest), &payload); err != nil {
		return "", "", nil, false
	}
	name = strings.TrimSpace(payload.Name)
	if name == "" {
		return "", "", nil, false
	}
	args, inputMap, err := decodeToolArguments(payload.Arguments)
	if err != nil {
		return "", "", nil, false
	}
	return name, args, inputMap, true
}

func toolCallMarkerLength(s string) int {
	const (
		marker      = "TOOLCALL:"
		markerUnder = "TOOL_CALL:"
	)
	if len(s) >= len(marker) && strings.EqualFold(s[:len(marker)], marker) {
		return len(marker)
	}
	if len(s) >= len(markerUnder) && strings.EqualFold(s[:len(markerUnder)], markerUnder) {
		return len(markerUnder)
	}
	return 0
}

func stripCodeFence(text string) string {
	if !strings.HasPrefix(text, "```") {
		return text
	}
	rest := text[3:]
	if newline := strings.IndexByte(rest, '\n'); newline >= 0 {
		text = rest[newline+1:]
	} else {
		text = rest
	}
	text = strings.TrimSpace(text)
	if strings.HasSuffix(text, "```") {
		text = strings.TrimSpace(strings.TrimSuffix(text, "```"))
	}
	return text
}

func decodeToolArguments(raw json.RawMessage) (string, map[string]any, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return "{}", map[string]any{}, nil
	}
	var encoded string
	if json.Unmarshal(raw, &encoded) == nil {
		inner := strings.TrimSpace(encoded)
		if inner == "" || inner == "null" {
			return "{}", map[string]any{}, nil
		}
		var input map[string]any
		if err := json.Unmarshal([]byte(inner), &input); err != nil {
			return "", nil, err
		}
		if input == nil {
			input = map[string]any{}
		}
		var compact bytes.Buffer
		if err := json.Compact(&compact, []byte(inner)); err != nil {
			return "", nil, err
		}
		return compact.String(), input, nil
	}
	var input map[string]any
	if err := json.Unmarshal(raw, &input); err != nil {
		return "", nil, err
	}
	if input == nil {
		input = map[string]any{}
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, raw); err != nil {
		return "", nil, err
	}
	return compact.String(), input, nil
}

func completionToolBody(prompt, reply, model, name, arguments string) map[string]any {
	return map[string]any{
		"id":      newID("chatcmpl-"),
		"object":  "chat.completion",
		"created": time.Now().Unix(),
		"model":   model,
		"choices": []map[string]any{{
			"index": 0,
			"message": map[string]any{
				"role":    "assistant",
				"content": nil,
				"tool_calls": []map[string]any{{
					"id":   newID("call_"),
					"type": "function",
					"function": map[string]string{
						"name":      name,
						"arguments": arguments,
					},
				}},
			},
			"finish_reason": "tool_calls",
		}},
		"usage": chatUsage(prompt, reply),
	}
}

func responseFunctionCall(id, callID, name, arguments, status string) map[string]any {
	return map[string]any{
		"type":      "function_call",
		"id":        id,
		"call_id":   callID,
		"name":      name,
		"arguments": arguments,
		"status":    status,
	}
}

// streamEmulated buffers the backend reply and then emits the chat
// completions SSE sequence for either a tool call or plain text. Emulation
// needs the complete reply before deciding, so it does not stream live
// token-by-token. An SSE keepalive comment commits the headers before Ask so
// slow backend replies do not look idle to clients.
func (s *server) streamEmulated(w http.ResponseWriter, ctx context.Context, prompt, session, model string, includeUsage bool, plan emulationPlan) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	sse := &sseWriter{
		w: w, rc: http.NewResponseController(w), id: newID("chatcmpl-"), created: time.Now().Unix(),
		model: model, prompt: prompt, includeUsage: includeUsage, used: session, cancel: cancel,
	}
	sse.keepAlive()
	if sse.broken {
		return
	}
	reply, used, err := s.cfg.Asker.Ask(ctx, prompt, session, func(string) {})
	if sse.broken {
		return
	}
	if used != "" {
		sse.used = used
	}
	if err != nil {
		_, code := s.classify(err)
		sse.start()
		sse.fail(errorBody("api_error", code, "Muse request failed: "+code+"."))
		return
	}
	name, args, _, isTool := plan.resolve(reply)
	if !isTool && plan.requireCall {
		sse.start()
		sse.fail(errorBody("api_error", "tool_call_required", toolCallRequiredMessage))
		return
	}
	if !isTool {
		sse.finish(reply)
		return
	}
	sse.start()
	sse.chunk(map[string]any{"tool_calls": []map[string]any{{
		"index": 0,
		"id":    newID("call_"),
		"type":  "function",
		"function": map[string]string{
			"name":      name,
			"arguments": args,
		},
	}}}, nil)
	finish := "tool_calls"
	sse.chunk(map[string]any{}, &finish)
	if sse.includeUsage {
		sse.usageChunk(chatUsage(prompt, reply))
	}
	sse.raw("[DONE]")
}

// streamEmulatedResponse buffers the backend reply and then emits either the
// existing Responses text event sequence or the function_call event sequence.
// Like the chat path, it does not stream live tokens and sends an early SSE
// keepalive comment before Ask.
func (s *server) streamEmulatedResponse(w http.ResponseWriter, ctx context.Context, prompt, session, previous string, store bool, model string, plan emulationPlan) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	e := &responseSSE{
		w: w, rc: http.NewResponseController(w), id: newID("resp_"),
		created: time.Now().Unix(), store: store, model: model, prompt: prompt, cancel: cancel,
	}
	e.keepAlive()
	if e.broken {
		return
	}
	reply, used, err := s.cfg.Asker.Ask(ctx, prompt, session, func(string) {})
	if e.broken {
		return
	}
	if err != nil {
		e.itemID = newID("msg_")
		e.writeHeaders()
		e.event("response.created", map[string]any{
			"response": responseBody(e.id, e.created, "in_progress", store, previous, []any{}, nil, model),
		})
		e.event("response.in_progress", map[string]any{
			"response": responseBody(e.id, e.created, "in_progress", store, previous, []any{}, nil, model),
		})
		_, code := s.classify(err)
		e.fail(code)
		return
	}
	name, args, _, isTool := plan.resolve(reply)
	if !isTool && plan.requireCall {
		e.itemID = newID("msg_")
		e.writeHeaders()
		e.event("response.created", map[string]any{
			"response": responseBody(e.id, e.created, "in_progress", store, previous, []any{}, nil, model),
		})
		e.event("response.in_progress", map[string]any{
			"response": responseBody(e.id, e.created, "in_progress", store, previous, []any{}, nil, model),
		})
		e.fail("tool_call_required")
		return
	}
	if !isTool {
		e.itemID = newID("msg_")
		e.writeHeaders()
		e.event("response.created", map[string]any{
			"response": responseBody(e.id, e.created, "in_progress", store, previous, []any{}, nil, model),
		})
		e.event("response.in_progress", map[string]any{
			"response": responseBody(e.id, e.created, "in_progress", store, previous, []any{}, nil, model),
		})
		e.event("response.output_item.added", map[string]any{
			"output_index": 0,
			"item":         responseItem(e.itemID, "", "in_progress"),
		})
		e.event("response.content_part.added", map[string]any{
			"item_id":       e.itemID,
			"output_index":  0,
			"content_index": 0,
			"part":          responsePart(""),
		})
		if reply != "" {
			e.delta(reply)
		}
		e.event("response.output_text.done", map[string]any{
			"item_id": e.itemID, "output_index": 0, "content_index": 0, "text": reply,
		})
		e.event("response.content_part.done", map[string]any{
			"item_id": e.itemID, "output_index": 0, "content_index": 0, "part": responsePart(reply),
		})
		e.event("response.output_item.done", map[string]any{
			"output_index": 0,
			"item":         responseItem(e.itemID, reply, "completed"),
		})
		done := map[string]any{
			"response": responseBody(e.id, e.created, "completed", store, previous, []any{
				responseItem(e.itemID, reply, "completed"),
			}, usageBody(prompt, reply), e.model),
		}
		if used != "" {
			done["x_muse_session"] = used
			if store {
				s.prev.put(e.id, used)
			}
		}
		e.event("response.completed", done)
		return
	}
	e.itemID = newID("fc_")
	callID := newID("call_")
	e.writeHeaders()
	e.event("response.created", map[string]any{
		"response": responseBody(e.id, e.created, "in_progress", store, previous, []any{}, nil, model),
	})
	e.event("response.in_progress", map[string]any{
		"response": responseBody(e.id, e.created, "in_progress", store, previous, []any{}, nil, model),
	})
	e.event("response.output_item.added", map[string]any{
		"output_index": 0,
		"item":         responseFunctionCall(e.itemID, callID, name, "", "in_progress"),
	})
	e.event("response.function_call_arguments.delta", map[string]any{
		"item_id": e.itemID, "output_index": 0, "delta": args,
	})
	e.event("response.function_call_arguments.done", map[string]any{
		"item_id": e.itemID, "output_index": 0, "arguments": args,
	})
	item := responseFunctionCall(e.itemID, callID, name, args, "completed")
	e.event("response.output_item.done", map[string]any{
		"output_index": 0,
		"item":         item,
	})
	done := map[string]any{
		"response": responseBody(e.id, e.created, "completed", store, previous, []any{item}, usageBody(prompt, reply), e.model),
	}
	if used != "" {
		done["x_muse_session"] = used
		if store {
			s.prev.put(e.id, used)
		}
	}
	e.event("response.completed", done)
}

// streamEmulatedAnthropic buffers the backend reply and then emits the
// Anthropic SSE events for a tool_use block or plain text. It does not stream
// live tokens and sends an early SSE keepalive comment before Ask.
func (s *server) streamEmulatedAnthropic(w http.ResponseWriter, ctx context.Context, prompt, session, model string, plan emulationPlan) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	a := &anthropicStream{
		sse:         &sseWriter{w: w, rc: http.NewResponseController(w), used: session, cancel: cancel},
		id:          newID("msg_"),
		model:       model,
		inputTokens: estimateTokens(prompt),
	}
	a.sse.keepAlive()
	if a.sse.broken {
		return
	}
	reply, used, err := s.cfg.Asker.Ask(ctx, prompt, session, func(string) {})
	if a.sse.broken {
		return
	}
	if used != "" {
		a.sse.used = used
	}
	if err != nil {
		status, code := s.classify(err)
		a.event("error", anthropicError(anthropicErrorTypeForStatus(status), "Muse request failed: "+code+"."))
		return
	}
	name, args, _, isTool := plan.resolve(reply)
	if !isTool && plan.requireCall {
		a.event("error", anthropicError("api_error", toolCallRequiredMessage))
		return
	}
	if !isTool {
		a.start()
		if reply != "" {
			a.text(reply)
		}
		a.event("content_block_stop", map[string]any{"type": "content_block_stop", "index": 0})
		a.event("message_delta", map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": "end_turn", "stop_sequence": nil}, "usage": map[string]int{"output_tokens": estimateTokens(reply)}})
		a.event("message_stop", map[string]any{"type": "message_stop"})
		return
	}
	a.writeHeaders()
	a.started = true
	a.event("message_start", map[string]any{"type": "message_start", "message": map[string]any{
		"id": a.id, "type": "message", "role": "assistant", "model": a.model, "content": []any{},
		"stop_reason": nil, "stop_sequence": nil, "usage": map[string]int{"input_tokens": a.inputTokens, "output_tokens": 0},
	}})
	a.event("content_block_start", map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]any{
		"type": "tool_use", "id": newID("toolu_"), "name": name, "input": map[string]any{},
	}})
	a.event("content_block_delta", map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]string{
		"type": "input_json_delta", "partial_json": args,
	}})
	a.event("content_block_stop", map[string]any{"type": "content_block_stop", "index": 0})
	a.event("message_delta", map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": "tool_use", "stop_sequence": nil}, "usage": map[string]int{"output_tokens": estimateTokens(reply)}})
	a.event("message_stop", map[string]any{"type": "message_stop"})
}
