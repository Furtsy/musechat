package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"net/url"
	"strings"
)

const (
	// MaxResourceBytes caps one resource read. Transcripts are user data, so the
	// limit is bounded separately from tool result output.
	MaxResourceBytes = 64 * 1024
	chatURIPrefix    = "muse://chat/"
)

type resource struct {
	URI         string `json:"uri"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	MIMEType    string `json:"mimeType,omitempty"`
}

type resourceContent struct {
	URI      string `json:"uri"`
	MIMEType string `json:"mimeType,omitempty"`
	Text     string `json:"text,omitempty"`
}

func chatResourceURI(id string) string {
	return chatURIPrefix + url.PathEscape(id)
}

// listResources exposes recent chats as user-selectable context in MCP
// clients. Tools remain the way to search or export; resources are for
// attaching one transcript without an extra tool round-trip.
func (s *Server) listResources(ctx context.Context) (map[string]any, *rpcError) {
	chats, err := s.Backend.Chats(ctx, defaultChatLimit)
	if err != nil {
		return nil, backendRPCError(err)
	}
	resources := make([]resource, 0, len(chats))
	for _, chat := range chats {
		id := strings.TrimSpace(chat.ID)
		if !validChatID(id) {
			continue
		}
		description := "Muse chat"
		if chat.UpdatedAt != "" {
			description += " · updated " + chat.UpdatedAt
		}
		resources = append(resources, resource{
			URI:         chatResourceURI(id),
			Name:        resourceName(chat.Title, id),
			Description: description,
			MIMEType:    "text/markdown",
		})
	}
	return map[string]any{"resources": resources}, nil
}

func (s *Server) resourceTemplates() map[string]any {
	return map[string]any{"resourceTemplates": []map[string]any{{
		"uriTemplate": chatURIPrefix + "{id}",
		"name":        "Muse chat",
		"description": "A Muse conversation rendered as Markdown.",
		"mimeType":    "text/markdown",
	}}}
}

func (s *Server) readResource(ctx context.Context, raw json.RawMessage) (map[string]any, *rpcError) {
	var params struct {
		URI string `json:"uri"`
	}
	if len(bytes.TrimSpace(raw)) == 0 || json.Unmarshal(raw, &params) != nil || strings.TrimSpace(params.URI) == "" {
		return nil, &rpcError{Code: -32602, Message: "uri is required"}
	}
	id, ok := chatIDFromURI(params.URI)
	if !ok {
		return nil, &rpcError{Code: -32602, Message: "unsupported resource uri"}
	}
	messages, err := s.Backend.History(ctx, id, maxHistoryLimit)
	if err != nil {
		return nil, backendRPCError(err)
	}
	if len(messages) == 0 {
		return nil, &rpcError{Code: -32002, Message: "resource not found"}
	}
	text := truncateResource(renderChat(id, messages))
	return map[string]any{"contents": []resourceContent{{
		URI:      params.URI,
		MIMEType: "text/markdown",
		Text:     text,
	}}}, nil
}

func backendRPCError(err error) *rpcError {
	return &rpcError{Code: -32000, Message: shortError(err)}
}

func validChatID(id string) bool {
	return id != "" && !strings.ContainsAny(id, "/?#")
}

func chatIDFromURI(uri string) (string, bool) {
	rest, ok := strings.CutPrefix(uri, chatURIPrefix)
	if !ok || rest == "" || strings.ContainsAny(rest, "/?#") {
		return "", false
	}
	id, err := url.PathUnescape(rest)
	if err != nil || !validChatID(id) {
		return "", false
	}
	return id, true
}

func resourceName(title, id string) string {
	name := strings.Join(strings.Fields(title), " ")
	if name == "" {
		name = "Muse chat " + id
	}
	runes := []rune(name)
	if len(runes) > 120 {
		name = string(runes[:119]) + "…"
	}
	return name
}

func renderChat(id string, messages []Message) string {
	var b strings.Builder
	b.WriteString("# Muse chat\n\n")
	b.WriteString("Session: `")
	b.WriteString(id)
	b.WriteString("`\n")
	for _, message := range messages {
		text := strings.TrimSpace(message.Text)
		if text == "" {
			continue
		}
		b.WriteString("\n## ")
		b.WriteString(roleLabel(message.Role))
		b.WriteString("\n\n")
		b.WriteString(text)
		b.WriteString("\n")
	}
	return b.String()
}

func roleLabel(role string) string {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case "user":
		return "User"
	case "assistant", "muse":
		return "Muse"
	case "":
		return "Message"
	default:
		runes := []rune(strings.TrimSpace(role))
		return strings.ToUpper(string(runes[0])) + string(runes[1:])
	}
}

func truncateResource(s string) string {
	if len(s) <= MaxResourceBytes {
		return s
	}
	const marker = "…[truncated]"
	cut := MaxResourceBytes - len(marker)
	for cut > 0 && cut < len(s) && (s[cut]&0xc0) == 0x80 {
		cut--
	}
	return s[:cut] + marker
}
