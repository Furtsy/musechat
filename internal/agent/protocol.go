// Package agent runs an experimental terminal coding agent on top of a plain
// text chat. The model proposes one action per reply in a fenced block; this
// package validates it, confines it to one workspace and asks the user before
// anything is written or executed.
package agent

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

// Tool names accepted in a muse-action block.
const (
	ToolRead    = "read_file"
	ToolList    = "list_dir"
	ToolSearch  = "search"
	ToolWrite   = "write_file"
	ToolReplace = "replace"
	ToolRun     = "run"
	ToolDone    = "done"
)

const (
	actionTag       = "muse-action"
	maxActionBytes  = 1 << 20
	maxPatternBytes = 512
)

// Action is one decoded tool call.
type Action struct {
	Tool    string `json:"tool"`
	Path    string `json:"path,omitempty"`
	Pattern string `json:"pattern,omitempty"`
	Content string `json:"content,omitempty"`
	Old     string `json:"old,omitempty"`
	New     string `json:"new,omitempty"`
	Command string `json:"command,omitempty"`
	Summary string `json:"summary,omitempty"`
	// hasContent and hasNew distinguish "" from absent for write_file/replace.
	hasContent, hasNew bool
}

// ParseAction extracts the single muse-action block from a model reply. prose
// is the reply text outside the block. Any problem is returned as an error whose
// text is safe to send back to the model.
func ParseAction(reply string) (act Action, prose string, err error) {
	blocks, prose, err := findBlocks(reply)
	if err != nil {
		return Action{}, prose, err
	}
	switch len(blocks) {
	case 0:
		return Action{}, prose, errors.New("no ```muse-action block found")
	case 1:
		act, err = decodeAction(blocks[0])
		return act, prose, err
	}
	return Action{}, prose, fmt.Errorf("found %d muse-action blocks; send exactly one per reply", len(blocks))
}

// findBlocks splits reply into muse-action block bodies and the prose between.
func findBlocks(reply string) (blocks []string, prose string, err error) {
	var outside, body []string
	in := false
	// outerChar and outerLen describe a non-action fence we are inside; a
	// muse-action fence quoted there is an example, not an action.
	var outerChar byte
	outerLen, actionLen := 0, 3
	for _, line := range strings.Split(strings.ReplaceAll(reply, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		char, n, rest := fenceRun(trimmed)
		switch {
		case in && char == '`' && rest == "" && n >= actionLen:
			in = false
			blocks = append(blocks, strings.Join(body, "\n"))
		case in:
			body = append(body, line)
		case outerLen > 0:
			if char == outerChar && n >= outerLen && rest == "" {
				outerLen = 0
			}
			outside = append(outside, line)
		case n >= 3 && char == '`' && strings.EqualFold(rest, actionTag):
			in, body, actionLen = true, nil, n
		case n >= 3 && (char != '`' || !strings.Contains(rest, "`")):
			outerChar, outerLen = char, n
			outside = append(outside, line)
		default:
			outside = append(outside, line)
		}
	}
	prose = strings.TrimSpace(strings.Join(outside, "\n"))
	if in {
		return nil, prose, errors.New("the muse-action block is not closed with ```")
	}
	return blocks, prose, nil
}

// fenceRun reports the fence character and run length at the start of a
// trimmed line, and the info string after it. A line that is not a fence has
// n < 3.
func fenceRun(trimmed string) (char byte, n int, rest string) {
	if trimmed == "" || (trimmed[0] != '`' && trimmed[0] != '~') {
		return 0, 0, trimmed
	}
	char = trimmed[0]
	for n < len(trimmed) && trimmed[n] == char {
		n++
	}
	return char, n, strings.TrimSpace(trimmed[n:])
}

// stringFields must hold a JSON string when present; null or numbers are errors.
var stringFields = []string{"tool", "path", "pattern", "content", "old", "new", "command", "summary"}

func decodeAction(body string) (Action, error) {
	if len(body) > maxActionBytes {
		return Action{}, errors.New("action is too large")
	}
	dec := json.NewDecoder(strings.NewReader(body))
	var raw map[string]json.RawMessage
	if err := dec.Decode(&raw); err != nil {
		return Action{}, fmt.Errorf("invalid JSON in muse-action: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return Action{}, errors.New("muse-action must hold exactly one JSON object")
	}
	for _, key := range stringFields {
		if v, ok := raw[key]; ok {
			if v = bytes.TrimSpace(v); len(v) == 0 || v[0] != '"' {
				return Action{}, fmt.Errorf("field %q must be a JSON string", key)
			}
		}
	}
	var act Action
	if err := json.Unmarshal([]byte(body), &act); err != nil {
		return Action{}, fmt.Errorf("invalid fields in muse-action: %w", err)
	}
	_, act.hasContent = raw["content"]
	_, act.hasNew = raw["new"]
	return act, act.validate(raw)
}

var allowedKeys = map[string][]string{
	ToolRead:    {"tool", "path"},
	ToolList:    {"tool", "path"},
	ToolSearch:  {"tool", "pattern", "path"},
	ToolWrite:   {"tool", "path", "content"},
	ToolReplace: {"tool", "path", "old", "new"},
	ToolRun:     {"tool", "command"},
	ToolDone:    {"tool", "summary"},
}

func (a Action) validate(raw map[string]json.RawMessage) error {
	keys, ok := allowedKeys[a.Tool]
	if !ok {
		return fmt.Errorf("unknown tool %q; use read_file, list_dir, search, write_file, replace, run or done", a.Tool)
	}
	for key := range raw {
		if !contains(keys, key) {
			return fmt.Errorf("field %q is not valid for tool %s", key, a.Tool)
		}
	}
	switch {
	case (a.Tool == ToolRead || a.Tool == ToolWrite || a.Tool == ToolReplace) && a.Path == "":
		return fmt.Errorf("%s needs \"path\"", a.Tool)
	case a.Tool == ToolSearch && (a.Pattern == "" || len(a.Pattern) > maxPatternBytes):
		return errors.New("search needs a non-empty \"pattern\" of at most 512 bytes")
	case a.Tool == ToolWrite && !a.hasContent:
		return errors.New("write_file needs \"content\"")
	case a.Tool == ToolReplace && (a.Old == "" || !a.hasNew):
		return errors.New("replace needs a non-empty \"old\" and a \"new\"")
	case a.Tool == ToolRun && strings.TrimSpace(a.Command) == "":
		return errors.New("run needs \"command\"")
	}
	return nil
}

func contains(list []string, s string) bool {
	for _, item := range list {
		if item == s {
			return true
		}
	}
	return false
}
