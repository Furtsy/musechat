package agent

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode"

	"github.com/Furtsy/musechat/internal/textutil"
)

// Paint colors text; an identity function when colors are off. It has the
// same shape as the CLI's painter.
type Paint func(color, text string) string

// Event types, one JSON object per line in --json mode.
const (
	EvStart    = "start"
	EvMessage  = "message"
	EvTool     = "tool"
	EvDiff     = "diff"
	EvDecision = "decision"
	EvApplied  = "applied"
	EvCommand  = "command"
	EvError    = "error"
	EvDone     = "done"
	EvSummary  = "summary"
)

// Event is one thing that happened during a run.
type Event struct {
	Type     string   `json:"type"`
	Step     int      `json:"step,omitempty"`
	Tool     string   `json:"tool,omitempty"`
	Path     string   `json:"path,omitempty"`
	Command  string   `json:"command,omitempty"`
	Text     string   `json:"text,omitempty"`
	Bytes    int64    `json:"bytes,omitempty"`
	Count    int      `json:"count,omitempty"`
	Millis   int64    `json:"ms,omitempty"`
	Exit     *int     `json:"exit,omitempty"`
	Decision string   `json:"decision,omitempty"`
	Backup   string   `json:"backup,omitempty"`
	Restore  string   `json:"restore,omitempty"`
	Files    []string `json:"files,omitempty"`
	Commands []string `json:"commands,omitempty"`
}

func JSONSink(w io.Writer) func(Event) {
	enc := json.NewEncoder(w)
	return func(e Event) { _ = enc.Encode(e) }
}

// HumanSink prints a concise step log. Model and file text is stripped of
// terminal control sequences first.
func HumanSink(w io.Writer, paint Paint) func(Event) {
	p := func(format string, args ...any) { _, _ = fmt.Fprintf(w, format+"\n", args...) }
	return func(e Event) {
		switch e.Type {
		case EvStart:
			p("%s %s", paint("bold", "musechat agent"), paint("dim", textutil.Safe(e.Text)))
		case EvMessage:
			p("%s %s", paint("cyan", "musechat:"), textutil.Safe(e.Text))
		case EvTool:
			p("%s", paint("dim", toolLine(e)))
		case EvDiff:
			_, _ = fmt.Fprint(w, ColorDiff(visible(e.Text), paint))
		case EvDecision:
			p("%s", paint("yellow", decisionLine(e)))
		case EvApplied:
			p("%s %s", paint("green", "applied"), textutil.Safe(e.Path))
			if e.Backup != "" {
				p("%s", paint("dim", "  original saved: "+textutil.Safe(e.Backup)+"\n  restore with: "+textutil.Safe(e.Restore)))
			}
		case EvCommand:
			p("%s", paint("dim", fmt.Sprintf("run %s -> exit %d (%s)", visibleLine(e.Command), *e.Exit, time.Duration(e.Millis)*time.Millisecond)))
		case EvError:
			p("%s %s", paint("red", "error:"), textutil.Safe(e.Text))
		case EvSummary:
			p("%s", paint("bold", summaryLine(e)))
		case EvDone:
			p("%s %s", paint("green", "done:"), textutil.Safe(e.Text))
		}
	}
}

// visible writes every character a terminal would hide, reorder or act on as
// <U+XXXX>, so what is approved is what is shown. Newlines and tabs stay.
func visible(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r == '\n' || r == '\t' || unicode.IsPrint(r) && r != '\u2800' && !unicode.In(r, unicode.Variation_Selector, unicode.Other_Default_Ignorable_Code_Point) {
			b.WriteRune(r)
			continue
		}
		fmt.Fprintf(&b, "<U+%04X>", r)
	}
	return b.String()
}

// visibleLine is visible for text that must stay on one line.
func visibleLine(s string) string { return strings.ReplaceAll(visible(s), "\n", "<U+000A>") }

func toolLine(e Event) string {
	target := textutil.Safe(e.Path)
	if e.Command != "" {
		target = visibleLine(e.Command)
	}
	line := textutil.Safe(e.Tool) + " " + target
	switch e.Tool {
	case ToolRead:
		line += " (" + humanSize(e.Bytes) + ")"
	case ToolList, ToolSearch:
		line += fmt.Sprintf(" (%d results)", e.Count)
	}
	return strings.TrimSpace(line)
}

func decisionLine(e Event) string {
	subject := textutil.Safe(e.Path)
	if e.Command != "" {
		subject = visibleLine(e.Command)
	}
	return fmt.Sprintf("%s %s: %s", textutil.Safe(e.Tool), subject, textutil.Safe(e.Decision))
}

func humanSize(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}

func summaryLine(e Event) string {
	files, cmds := "none", "none"
	if len(e.Files) > 0 {
		files = textutil.Safe(strings.Join(e.Files, ", "))
	}
	if len(e.Commands) > 0 {
		cmds = visibleLine(strings.Join(e.Commands, "; "))
	}
	return fmt.Sprintf("summary: %d steps; files changed: %s; commands run: %s", e.Step, files, cmds)
}
