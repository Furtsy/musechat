package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

const (
	wideMin     = 80 // below this the chat list becomes an overlay
	sideWidth   = 28
	menuWidth   = 56
	menuNameCol = 18
	newChipText = " ↓ new messages "
	hintLong    = "↵ send · ⌥↵ newline · / commands"
	hintShort   = "↵ send"
	demoBanner  = "Demo mode: sample data, nothing is sent to Muse"
)

// layout is the geometry of one frame. Everything is derived from the
// terminal size and the current state, so a resize needs no bookkeeping.
type layout struct {
	narrow, side bool
	banner       int
	sideW, mainW int
	bodyH        int
	inputRows    int
	inputH       int
	hint         bool
	inputInner   int
	convH, cw    int
}

func (m *Model) layout() layout {
	l := layout{narrow: m.w < wideMin}
	l.side = !l.narrow && !m.sideOff
	if m.opts.Demo {
		l.banner = 1
	}
	l.bodyH = max(m.h-2-l.banner, 1)
	if l.side {
		l.sideW = min(sideWidth, m.w/3)
	}
	l.mainW = m.w - l.sideW
	l.cw = max(l.mainW-2, 1)
	l.inputInner = max(l.mainW-6, 1)
	l.hint = l.bodyH >= 9
	extra := 2
	if l.hint {
		extra = 3
	}
	l.inputRows = max(min(m.inputRowsFor(l.inputInner), l.bodyH-extra-1), 1)
	l.inputH = l.inputRows + extra
	l.convH = max(l.bodyH-l.inputH, 0)
	return l
}

// View renders exactly m.h rows of at most m.w cells.
func (m *Model) View() string {
	m.syncConv()
	l := m.layout()
	rows := []string{m.topBar()}
	if l.banner > 0 {
		rows = append(rows, m.demoRow())
	}
	rows = append(rows, m.body(l)...)
	rows = append(rows, m.footer())
	return fitFrame(rows, m.w, m.h)
}

// fitFrame clips every row to w cells and the frame to h rows.
func fitFrame(rows []string, w, h int) string {
	out := make([]string, 0, h)
	for _, row := range rows {
		if len(out) == h {
			break
		}
		out = append(out, ansi.Truncate(row, w, ""))
	}
	for len(out) < h {
		out = append(out, "")
	}
	return strings.Join(out, "\n")
}

func (m *Model) topBar() string {
	left := " " + m.st.brand.Render("◆ musechat")
	status := m.st.good.Render("●") + " " + m.st.dim.Render("online")
	if m.opts.Demo {
		status = m.st.warn.Render("●") + " " + m.st.dim.Render("demo")
	}
	budget := m.w - ansi.StringWidth(left) - 2
	account := m.st.dim.Render(ansi.Truncate(chatTitle(m.account), max(budget/3, 4), "…"))
	fixed := ansi.StringWidth(account) + ansi.StringWidth(status) + 4
	title := ""
	if room := budget - fixed - 2; room >= 6 {
		title = m.st.bold.Render(ansi.Truncate(chatTitle(m.current.Title), room, "…")) + m.st.faint.Render("  │  ")
	}
	right := title + account + m.st.faint.Render("  │  ") + status + " "
	if ansi.StringWidth(right) > budget {
		right = status + " "
	}
	gap := max(m.w-ansi.StringWidth(left)-ansi.StringWidth(right), 1)
	return left + strings.Repeat(" ", gap) + right
}

func (m *Model) demoRow() string {
	return padTo(" "+m.st.warn.Render("◆ ")+m.st.dim.Render(demoBanner), m.w)
}

type chip struct{ key, label string }

func (m *Model) footerChips() []chip {
	if m.focus == focusSidebar && m.filtering {
		return []chip{{"↑↓", "select"}, {"↵", "open"}, {"Esc", "clear"}, {"Tab", "back"}, {"^C", "quit"}}
	}
	if m.focus == focusSidebar {
		return []chip{{"↑↓", "select"}, {"↵", "open"}, {"/", "filter"}, {"n", "new chat"}, {"Esc", "back"}, {"^C", "quit"}}
	}
	return []chip{{"Tab", "chats"}, {"/", "commands"}, {"^N", "new chat"}, {"PgUp/PgDn", "scroll"}, {"F1", "help"}, {"^C", "quit"}}
}

func (m *Model) footer() string {
	chips := m.footerChips()
	for ; len(chips) > 1; chips = chips[:len(chips)-1] {
		if m.footerWidth(chips) <= m.w {
			break
		}
	}
	parts := make([]string, len(chips))
	for i, c := range chips {
		parts[i] = m.chipText(c)
	}
	return " " + strings.Join(parts, "  ")
}

func (m *Model) chipText(c chip) string {
	key := m.st.keyChip.Render(" " + c.key + " ")
	if !m.st.color {
		key = "[" + c.key + "]"
	}
	return key + " " + m.st.keyLabel.Render(c.label)
}

func (m *Model) footerWidth(chips []chip) int {
	w := 1
	for i, c := range chips {
		if i > 0 {
			w += 2
		}
		w += ansi.StringWidth(m.chipText(c))
	}
	return w
}

func (m *Model) body(l layout) []string {
	if l.narrow && m.overlay {
		return m.sideBox(m.w, l.bodyH)
	}
	main := m.mainRows(l)
	if !l.side {
		return main
	}
	side := m.sideBox(l.sideW, l.bodyH)
	rows := make([]string, l.bodyH)
	for i := range rows {
		rows[i] = side[i] + main[i]
	}
	return rows
}

func (m *Model) mainRows(l layout) []string {
	conv := m.convRows(l)
	conv = m.overlayMenu(conv, l)
	rows := append(conv, m.inputBox(l)...)
	if m.showHelp {
		rows = overlay(rows, m.helpBox(l), 1, 1)
	}
	return rows
}

// convRows returns convH rows, each exactly mainW wide.
func (m *Model) convRows(l layout) []string {
	var lines []string
	if len(m.msgs) == 0 && m.pending == nil {
		lines = m.welcome(l.cw, l.convH)
	} else {
		all := append(append([]string(nil), m.conv.lines...), m.tailLines()...)
		lo := min(m.conv.offset, len(all))
		lines = all[lo:min(lo+l.convH, len(all))]
	}
	rows := make([]string, l.convH)
	for i := range rows {
		line := ""
		if i < len(lines) {
			line = lines[i]
		}
		rows[i] = " " + padTo(line, l.cw) + " "
	}
	if below := m.conv.total - m.conv.offset - l.convH; !m.conv.follow && below > 0 && l.convH > 0 {
		text := fmt.Sprintf(" ↓ %d more · PgDn ", below)
		if m.conv.unseen {
			text = newChipText
		}
		chipRow := l.convH - 1
		chip := []string{m.st.accentBold.Render(text)}
		rows[chipRow] = overlay(rows[chipRow:chipRow+1], chip, l.mainW-1-ansi.StringWidth(text), 0)[0]
	}
	return rows
}

// overlayMenu floats the slash-command list just above the input.
func (m *Model) overlayMenu(rows []string, l layout) []string {
	if !m.menu.open() || l.convH < 3 {
		return rows
	}
	visible := min(len(m.menu.items), l.convH-2)
	first := min(max(m.menu.selected-visible+1, 0), len(m.menu.items)-visible)
	inner := min(menuWidth, l.cw-2)
	box := make([]string, 0, visible)
	for i := first; i < first+visible; i++ {
		box = append(box, m.menuRow(i, inner))
	}
	framed := frame(box, inner+2, m.st.borderFocus)
	return overlay(rows, framed, 1, l.convH-len(framed))
}

func (m *Model) menuRow(i, inner int) string {
	c := m.menu.items[i]
	name := padTo(c.Name, menuNameCol)
	if i == m.menu.selected {
		fill := m.st.fill
		return padTo(fill.Render(" ")+m.st.menuSel.Render(name)+m.st.selTime.Render(c.Desc), inner)
	}
	return padTo(" "+m.st.menuItem.Render(name)+m.st.menuDesc.Render(c.Desc), inner)
}

// inputBox draws the rounded input and, when there is room, a dim key hint
// line below it. The border stays unbroken.
func (m *Model) inputBox(l layout) []string {
	border := m.st.border
	if m.focus == focusInput {
		border = m.st.borderFocus
	}
	bw := l.mainW - 2
	lines := strings.Split(m.input.View(), "\n")
	rows := make([]string, 0, l.inputH)
	rows = append(rows, border.Render("╭"+strings.Repeat("─", max(bw-2, 0))+"╮"))
	for i := 0; i < l.inputRows; i++ {
		line := ""
		if i < len(lines) {
			line = lines[i]
		}
		rows = append(rows, border.Render("│")+" "+padTo(line, l.inputInner)+" "+border.Render("│"))
	}
	rows = append(rows, border.Render("╰"+strings.Repeat("─", max(bw-2, 0))+"╯"))
	for i, row := range rows {
		rows[i] = " " + padTo(row, bw) + " "
	}
	if l.hint {
		rows = append(rows, " "+padTo(m.inputHint(bw), bw)+" ")
	}
	return rows
}

func (m *Model) inputHint(bw int) string {
	hint := hintLong
	if bw < ansi.StringWidth(hint)+2 {
		hint = hintShort
	}
	return alignRight(m.st.faint.Render(hint)+" ", bw)
}

// overlay draws box over rows at column x, row y.
func overlay(rows, box []string, x, y int) []string {
	out := append([]string(nil), rows...)
	for i, line := range box {
		r := y + i
		if r < 0 || r >= len(out) {
			continue
		}
		w := ansi.StringWidth(line)
		full := max(ansi.StringWidth(out[r]), x+w)
		base := padTo(out[r], full)
		out[r] = padTo(ansi.Truncate(base, x, "")+line+ansi.TruncateLeft(base, x+w, ""), full)
	}
	return out
}

func (m *Model) helpBox(l layout) []string {
	rows := []struct{ k, d string }{
		{"Enter", "send message"},
		{"Alt+Enter / Ctrl+J", "new line"},
		{"/", "commands, Tab completes"},
		{"Up / Down", "recall earlier messages"},
		{"Tab", "chat list, Esc to leave"},
		{"/ (in chat list)", "filter by title, Esc clears"},
		{"Ctrl+B", "show or hide chat list"},
		{"Ctrl+N", "new chat"},
		{"PgUp / PgDn", "scroll (wheel, Ctrl+U/D)"},
		{"Esc", "close menu, cancel reply"},
		{"F1", "this help"},
		{"Ctrl+C", "quit"},
	}
	inner := min(max(l.cw-2, 10), 54)
	box := []string{padTo(" "+m.st.accentBold.Render("Keyboard"), inner)}
	for _, r := range rows {
		box = append(box, padTo(" "+m.st.bold.Render(padTo(r.k, 20))+m.st.dim.Render(r.d), inner))
	}
	return frame(box, inner+2, m.st.borderFocus)
}

// frame wraps rows (each exactly w-2 wide) in a rounded border.
func frame(rows []string, w int, border lipgloss.Style) []string {
	if w < 2 {
		return rows
	}
	bar := border.Render("│")
	out := []string{border.Render("╭" + strings.Repeat("─", w-2) + "╮")}
	for _, row := range rows {
		out = append(out, bar+padTo(row, w-2)+bar)
	}
	return append(out, border.Render("╰"+strings.Repeat("─", w-2)+"╯"))
}

// padTo pads or truncates s to exactly w cells.
func padTo(s string, w int) string {
	if cur := ansi.StringWidth(s); cur > w {
		return ansi.Truncate(s, w, "")
	} else if cur < w {
		return s + strings.Repeat(" ", w-cur)
	}
	return s
}
