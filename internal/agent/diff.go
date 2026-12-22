package agent

import (
	"fmt"
	"strings"
)

const (
	diffContext  = 3
	maxDiffCells = 4_000_000
)

type diffOp struct {
	kind byte // ' ', '-' or '+'
	text string
}

// UnifiedDiff renders a unified diff of old and new for display.
func UnifiedDiff(name, old, new string) string {
	a, b := splitLines(old), splitLines(new)
	ops := lineOps(a, b)
	var out strings.Builder
	fmt.Fprintf(&out, "--- a/%s\n+++ b/%s\n", name, name)
	hunkText := hunks(ops)
	for _, h := range hunkText {
		out.WriteString(h)
	}
	if len(hunkText) == 0 && old != new {
		out.WriteString("(the contents differ, but no line-level change could be shown)\n")
	}
	return out.String()
}

// noNewline marks a last line that has no terminating newline, so a change that
// only adds or removes the final newline still differs.
const noNewline = "\x00\\ No newline at end of file"

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	lines := strings.Split(strings.TrimSuffix(s, "\n"), "\n")
	if !strings.HasSuffix(s, "\n") {
		lines[len(lines)-1] += noNewline
	}
	return lines
}

// lineOps diffs line slices: common prefix and suffix are trimmed, the middle
// uses an LCS table, and a huge middle falls back to delete-all/insert-all.
func lineOps(a, b []string) []diffOp {
	pre := 0
	for pre < len(a) && pre < len(b) && a[pre] == b[pre] {
		pre++
	}
	suf := 0
	for suf < len(a)-pre && suf < len(b)-pre && a[len(a)-1-suf] == b[len(b)-1-suf] {
		suf++
	}
	var ops []diffOp
	for _, l := range a[:pre] {
		ops = append(ops, diffOp{' ', l})
	}
	ops = append(ops, middleOps(a[pre:len(a)-suf], b[pre:len(b)-suf])...)
	for _, l := range a[len(a)-suf:] {
		ops = append(ops, diffOp{' ', l})
	}
	return ops
}

func middleOps(a, b []string) []diffOp {
	var ops []diffOp
	if int64(len(a))*int64(len(b)) > maxDiffCells {
		for _, l := range a {
			ops = append(ops, diffOp{'-', l})
		}
		for _, l := range b {
			ops = append(ops, diffOp{'+', l})
		}
		return ops
	}
	lcs := make([][]int32, len(a)+1)
	for i := range lcs {
		lcs[i] = make([]int32, len(b)+1)
	}
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else {
				lcs[i][j] = max(lcs[i+1][j], lcs[i][j+1])
			}
		}
	}
	i, j := 0, 0
	for i < len(a) || j < len(b) {
		switch {
		case i < len(a) && j < len(b) && a[i] == b[j]:
			ops = append(ops, diffOp{' ', a[i]})
			i++
			j++
		case i < len(a) && (j == len(b) || lcs[i+1][j] >= lcs[i][j+1]):
			ops = append(ops, diffOp{'-', a[i]})
			i++
		default:
			ops = append(ops, diffOp{'+', b[j]})
			j++
		}
	}
	return ops
}

// hunks groups ops into @@ hunks with diffContext lines around each change.
func hunks(ops []diffOp) []string {
	var out []string
	n := len(ops)
	for i := 0; i < n; {
		if ops[i].kind == ' ' {
			i++
			continue
		}
		start := max(i-diffContext, 0)
		last := i
		for j := i; j < n && j-last <= 2*diffContext; j++ {
			if ops[j].kind != ' ' {
				last = j
			}
		}
		end := min(last+diffContext+1, n)
		out = append(out, renderHunk(ops, start, end))
		i = end
	}
	return out
}

func renderHunk(ops []diffOp, start, end int) string {
	oldStart, newStart := 1, 1
	for _, op := range ops[:start] {
		if op.kind != '+' {
			oldStart++
		}
		if op.kind != '-' {
			newStart++
		}
	}
	var body strings.Builder
	oldN, newN := 0, 0
	for _, op := range ops[start:end] {
		text, missingNL := strings.CutSuffix(op.text, noNewline)
		text = strings.ReplaceAll(text, "\r", "<CR>")
		body.WriteString(string(op.kind) + text + "\n")
		if missingNL {
			body.WriteString("\\ No newline at end of file\n")
		}
		if op.kind != '+' {
			oldN++
		}
		if op.kind != '-' {
			newN++
		}
	}
	// An empty side starts at the line before, as in git: -0,0 for an empty file.
	if oldN == 0 {
		oldStart--
	}
	if newN == 0 {
		newStart--
	}
	return fmt.Sprintf("@@ -%d,%d +%d,%d @@\n%s", oldStart, oldN, newStart, newN, body.String())
}

func ColorDiff(diff string, paint Paint) string {
	lines := strings.Split(strings.TrimSuffix(diff, "\n"), "\n")
	for i, l := range lines {
		switch {
		case strings.HasPrefix(l, "+++"), strings.HasPrefix(l, "---"):
			lines[i] = paint("bold", l)
		case strings.HasPrefix(l, "@@"):
			lines[i] = paint("cyan", l)
		case strings.HasPrefix(l, "+"):
			lines[i] = paint("green", l)
		case strings.HasPrefix(l, "-"):
			lines[i] = paint("red", l)
		}
	}
	return strings.Join(lines, "\n") + "\n"
}
