package tui

import (
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/Furtsy/musechat/internal/textutil"
)

const (
	wheelStep   = 3
	clockLayout = "3:04 PM"
	thinkingMsg = "Muse is thinking…"
	streamMark  = "▍"
	userMargin  = 4 // columns kept free beside a user chip
	userMaxFrac = 4 // user chips use at most (frac-1)/frac of the pane
)

var spinFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// convState holds the rendered conversation and the scroll position.
type convState struct {
	lines  []string
	offset int // index of the first visible line
	follow bool
	unseen bool
	dirty  bool
	width  int
	total  int
	height int

	cache []rowCache // per-message rendered rows, see buildConv
}

// rowCache is one message's rendered rows with the inputs they depend on.
type rowCache struct {
	role      Role
	text      string
	at        time.Time
	cw        int
	streaming bool
	rows      []string
}

func (m *Model) addMessage(role Role, text string) {
	m.msgs = append(m.msgs, Message{Role: role, Text: text, At: m.now()})
	m.touchConv()
}

// touchConv marks the conversation changed. New content does not move a
// reader who scrolled up; it only raises the "new messages" chip.
func (m *Model) touchConv() {
	m.conv.dirty = true
	if !m.conv.follow {
		m.conv.unseen = true
	}
}

// syncConv rebuilds the line cache when needed and clamps the scroll offset.
func (m *Model) syncConv() {
	l := m.layout()
	if m.conv.dirty || m.conv.width != l.cw {
		m.conv.lines = m.buildConv(l.cw)
		m.conv.width, m.conv.dirty = l.cw, false
	}
	m.conv.height = l.convH
	m.conv.total = len(m.conv.lines) + len(m.tailLines())
	top := max(m.conv.total-l.convH, 0)
	if m.conv.follow {
		m.conv.offset = top
	}
	m.conv.offset = min(max(m.conv.offset, 0), top)
	if m.conv.offset >= top {
		m.conv.follow, m.conv.unseen = true, false
	}
}

// scrollBy moves the view by n lines (negative is up).
func (m *Model) scrollBy(n int) {
	m.syncConv()
	top := max(m.conv.total-m.conv.height, 0)
	m.conv.offset = min(max(m.conv.offset+n, 0), top)
	m.conv.follow = m.conv.offset >= top
	if m.conv.follow {
		m.conv.unseen = false
	}
}

func (m *Model) page(dir int, half bool) {
	step := max(m.conv.height-1, 1)
	if half {
		step = max(m.conv.height/2, 1)
	}
	m.scrollBy(dir * step)
}

// buildConv renders every message to lines of at most cw cells.
func (m *Model) buildConv(cw int) []string {
	var out []string
	for i, msg := range m.msgs {
		text := strings.TrimSpace(textutil.Safe(msg.Text))
		if text == "" && msg.Role != RoleMuse {
			continue
		}
		if len(out) > 0 {
			out = append(out, "")
		}
		out = append(out, m.messageRows(i, msg, text, cw)...)
	}
	if len(m.conv.cache) > len(m.msgs) {
		m.conv.cache = m.conv.cache[:len(m.msgs)]
	}
	return out
}

// messageRows renders message i, reusing the previous rows when neither the
// message nor the width changed. While a reply streams only the streaming
// message misses the cache.
func (m *Model) messageRows(i int, msg Message, text string, cw int) []string {
	for len(m.conv.cache) <= i {
		m.conv.cache = append(m.conv.cache, rowCache{})
	}
	streaming := i == m.stream
	c := &m.conv.cache[i]
	if c.rows != nil && c.role == msg.Role && c.cw == cw && c.streaming == streaming &&
		c.at.Equal(msg.At) && c.text == text {
		return c.rows
	}
	rows := m.renderMessage(msg, text, streaming, cw)
	if rows == nil {
		rows = []string{}
	}
	*c = rowCache{role: msg.Role, text: text, at: msg.At, cw: cw, streaming: streaming, rows: rows}
	return rows
}

func (m *Model) renderMessage(msg Message, text string, streaming bool, cw int) []string {
	switch msg.Role {
	case RoleUser:
		return m.userChip(msg, text, cw)
	case RoleMuse:
		return m.museMessage(msg, text, streaming, cw)
	case RoleError:
		out := prefixed(wrapPlain(text, cw-2), m.st.danger.Render("✗ "), "  ", m.st.danger)
		if next := errorNext(text); next != "" {
			out = append(out, prefixed(wrapPlain(next, cw-2), "  ", "  ", m.st.dim)...)
		}
		return out
	case RoleHelp:
		return renderMarkdown(text, cw, &m.st)
	default:
		return prefixed(wrapPlain(text, cw-2), m.st.faint.Render("· "), "  ", m.st.dim)
	}
}

func prefixed(lines []string, first, rest string, style lipgloss.Style) []string {
	out := make([]string, len(lines))
	for i, line := range lines {
		lead := rest
		if i == 0 {
			lead = first
		}
		out[i] = lead + style.Render(line)
	}
	return out
}

func (m *Model) clock(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format(clockLayout)
}

func (m *Model) museMessage(msg Message, text string, streaming bool, cw int) []string {
	head := m.st.accent.Render("◆") + " " + m.st.bold.Render("Muse")
	if c := m.clock(msg.At); c != "" {
		head += "  " + m.st.faint.Render(c)
	}
	width := cw - 2
	if streaming {
		width--
	}
	body := renderMarkdown(text, width, &m.st)
	if streaming {
		if len(body) == 0 {
			body = []string{""}
		}
		body[len(body)-1] += m.st.accent.Render(streamMark)
	}
	out := []string{head}
	for _, line := range body {
		out = append(out, "  "+line)
	}
	return out
}

// userChip draws the right-aligned blue bubble with the time under it.
func (m *Model) userChip(msg Message, text string, cw int) []string {
	maxText := max(min(cw-userMargin, cw*(userMaxFrac-1)/userMaxFrac)-2, 4)
	lines := wrapPlain(text, maxText)
	widest := 0
	for _, line := range lines {
		widest = max(widest, ansi.StringWidth(line))
	}
	var out []string
	if m.st.color {
		for _, line := range lines {
			pad := strings.Repeat(" ", widest-ansi.StringWidth(line))
			out = append(out, alignRight(m.st.userChip.Render(" "+line+pad+" "), cw))
		}
	} else {
		bar := strings.Repeat("─", widest+2)
		out = append(out, alignRight("╭"+bar+"╮", cw))
		for _, line := range lines {
			pad := strings.Repeat(" ", widest-ansi.StringWidth(line))
			out = append(out, alignRight("│ "+line+pad+" │", cw))
		}
		out = append(out, alignRight("╰"+bar+"╯", cw))
	}
	if c := m.clock(msg.At); c != "" {
		out = append(out, alignRight(m.st.userTime.Render(c), cw))
	}
	return out
}

func alignRight(s string, width int) string {
	return strings.Repeat(" ", max(width-ansi.StringWidth(s), 0)) + s
}

// tailLines are the rows below the last message that change every frame.
func (m *Model) tailLines() []string {
	if m.pending == nil || m.stream >= 0 {
		return nil
	}
	spin := m.st.accent.Render(spinFrames[m.spin%len(spinFrames)])
	row := spin + " " + m.st.dim.Italic(true).Render(thinkingMsg)
	if len(m.msgs) == 0 {
		return []string{row}
	}
	return []string{"", row}
}

var examplePrompts = []string{
	"Plan my week around Thursday's launch",
	"Draft a friendly reminder for the team",
	"Explain this error in plain words",
}

// errorNext tells the reader what to do about well-known failures.
func errorNext(text string) string {
	t := strings.ToLower(text)
	switch {
	case strings.Contains(t, "not signed in"), strings.Contains(t, "unauthor"), strings.Contains(t, "401"),
		strings.Contains(t, "session expired"), strings.Contains(t, "log in"), strings.Contains(t, "login"):
		return "Not signed in. Quit and run musechat login"
	case strings.Contains(t, "timeout"), strings.Contains(t, "connection"), strings.Contains(t, "no such host"), strings.Contains(t, "network"):
		return "Check your connection, then send again."
	}
	return ""
}

// welcome is the empty-state screen: the mascot, a greeting and a hint.
func (m *Model) welcome(cw, ch int) []string {
	head := []string{
		m.st.bold.Render("Muse is ready."),
		m.st.dim.Render("Type a message, or / for commands. Try:"),
	}
	var prompts []string
	widest := 0
	for _, ex := range examplePrompts {
		widest = max(widest, ansi.StringWidth(ex)+2)
	}
	indent := strings.Repeat(" ", max((cw-widest)/2, 0))
	for _, ex := range examplePrompts {
		prompts = append(prompts, indent+m.st.accent.Render("›")+" "+m.st.text.Render(ex))
	}
	var block []string
	if art := m.welcomeMascot(cw, ch, len(head)); art != nil {
		for _, line := range art {
			block = append(block, center(line, cw))
		}
		block = append(block, "")
	}
	for _, line := range head {
		block = append(block, center(line, cw))
	}
	if ch >= len(block)+len(prompts)+3 {
		block = append(append(block, ""), prompts...)
	}
	top := max((ch-len(block))/2, 0)
	out := make([]string, 0, ch)
	for range top {
		out = append(out, "")
	}
	return append(out, block...)
}

// welcomeMascot picks the full mark, the compact one, or nil when neither fits.
func (m *Model) welcomeMascot(cw, ch, headRows int) []string {
	switch {
	case cw >= mascotWidth && ch >= len(m.st.mascot)+headRows+2:
		return m.st.mascot
	case cw >= mascotCompactWidth && ch >= len(m.st.mascotCompact)+headRows+2:
		return m.st.mascotCompact
	}
	return nil
}

func center(s string, width int) string {
	return strings.Repeat(" ", max((width-ansi.StringWidth(s))/2, 0)) + s
}
