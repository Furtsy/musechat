package agent

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestEventSinks(t *testing.T) {
	var jb, hb bytes.Buffer
	exit := 0
	events := []Event{
		{Type: EvStart, Text: "/work/proj"},
		{Type: EvMessage, Text: "hi \x1b]0;evil\x07there"},
		{Type: EvTool, Tool: ToolRead, Path: "internal/x.go", Bytes: 2150},
		{Type: EvCommand, Command: "go test ./...", Exit: &exit, Millis: 1200},
		{Type: EvSummary, Step: 3, Files: []string{"a.go"}, Commands: []string{"go test"}},
	}
	js, hs := JSONSink(&jb), HumanSink(&hb, noPaint)
	for _, e := range events {
		js(e)
		hs(e)
	}
	lines := strings.Split(strings.TrimSpace(jb.String()), "\n")
	if len(lines) != len(events) {
		t.Fatalf("want one line per event, got %d", len(lines))
	}
	for _, l := range lines {
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil || m["type"] == nil {
			t.Errorf("bad JSON line %q: %v", l, err)
		}
	}
	human := hb.String()
	for _, want := range []string{"read_file internal/x.go (2.1 KB)", "run go test ./... -> exit 0", "files changed: a.go"} {
		if !strings.Contains(human, want) {
			t.Errorf("human log lacks %q:\n%s", want, human)
		}
	}
	if strings.Contains(human, "\x1b") {
		t.Errorf("terminal escapes reached the screen: %q", human)
	}
}
