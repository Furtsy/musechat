package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/muesli/termenv"
)

// Benchmarks for the markdown renderer and the conversation row builder:
//
//	go test -run xxx -bench . -benchtime 200ms ./internal/tui

var (
	benchSinkLines []string
	benchSinkCount int
)

// longBenchLine returns one unbroken paragraph line of about n cells: the
// worst case for the word wrapper.
func longBenchLine(n int) string {
	words := make([]string, 0, n/7+1)
	for total := 0; total < n; total += 7 {
		words = append(words, "stream")
	}
	return strings.Join(words, " ")
}

// benchDoc builds a deterministic markdown document of roughly target bytes
// mixing headings, long lines, lists, code fences, tables, quotes and CJK.
func benchDoc(target int) string {
	parts := []string{
		longBenchLine(220) + "\n\n",
		"- bullet one\n- bullet two with `inline code`\n- CJK 条目 宽字符 😄\n- [link](https://example.com/a/very/long/path)\n\n",
		"1. first numbered\n2. second numbered\n   - nested bullet\n\n",
		"```go\nfunc main() {\n\tfmt.Println(\"" + longBenchLine(80) + "\")\n}\n```\n\n",
		"| Column A | Column B | Column C |\n| --- | --- | --- |\n| one | two | three |\n| much longer cell content | x | 中文 |\n\n",
		"> quoted text that goes on for a while and should wrap at narrow widths\n\n",
		"---\n\n",
		longBenchLine(500) + "\n\n",
	}
	var b strings.Builder
	for i := 0; b.Len() < target; i++ {
		fmt.Fprintf(&b, "## Section %d\n\n", i)
		b.WriteString(parts[i%len(parts)])
	}
	return b.String()
}

func BenchmarkRenderMarkdown(b *testing.B) {
	st := testStyles(false)
	for _, size := range []struct {
		name  string
		bytes int
	}{
		{"small", 200},
		{"5KB", 5 << 10},
		{"100KB", 100 << 10},
	} {
		src := benchDoc(size.bytes)
		b.Run(size.name, func(b *testing.B) {
			b.SetBytes(int64(len(src)))
			for b.Loop() {
				benchSinkLines = renderMarkdown(src, 80, st)
			}
		})
	}
}

// benchConvModel builds a deterministic conversation: alternating user turns
// and markdown-heavy muse replies plus one error, on the demo backend.
func benchConvModel(w, h int) *Model {
	backend := NewDemoBackend(fixedNow)
	backend.(*demoBackend).delay = 0
	m := NewModel(Options{
		Backend: backend, Color: false, Profile: termenv.TrueColor, Demo: true,
		Now: func() time.Time { return fixedNow },
	})
	m.SetSize(w, h)
	m.Update(m.loadInitial()())
	for i := 0; i < 10; i++ {
		m.addMessage(RoleUser, "please review the renderer output below, it looks too wide at 80 columns?")
		m.addMessage(RoleMuse, benchDoc(2<<10))
	}
	m.addMessage(RoleError, "stream interrupted: connection reset by peer")
	return m
}

// BenchmarkSyncConv forces the expensive path: touchConv marks the
// conversation dirty so syncConv re-renders every message.
func BenchmarkSyncConv(b *testing.B) {
	m := benchConvModel(120, 40)
	m.syncConv()
	for b.Loop() {
		m.touchConv()
		m.syncConv()
	}
	benchSinkCount = m.conv.total
}

// BenchmarkConvRows measures the padded slicing done for every rendered frame.
func BenchmarkConvRows(b *testing.B) {
	m := benchConvModel(120, 40)
	m.syncConv()
	l := m.layout()
	for b.Loop() {
		rows := m.convRows(l)
		benchSinkCount = len(rows)
	}
}

// BenchmarkSyncConvCold drops the row cache first, so every message renders.
func BenchmarkSyncConvCold(b *testing.B) {
	m := benchConvModel(120, 40)
	m.syncConv()
	for b.Loop() {
		m.conv.cache = nil
		m.touchConv()
		m.syncConv()
	}
	benchSinkCount = m.conv.total
}

// BenchmarkSyncConvStream appends a chunk to the last reply per iteration, the
// way a streaming reply does: only that message should be re-rendered.
func BenchmarkSyncConvStream(b *testing.B) {
	m := benchConvModel(120, 40)
	m.addMessage(RoleMuse, benchDoc(2<<10))
	m.stream = len(m.msgs) - 1
	m.syncConv()
	for b.Loop() {
		m.msgs[m.stream].Text += " more streamed words"
		m.touchConv()
		m.syncConv()
	}
	benchSinkCount = m.conv.total
}
