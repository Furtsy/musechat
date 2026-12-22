package tui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/Furtsy/musechat/internal/textutil"
)

const (
	timeColWidth = 3
	newLabel     = "+ new"
	chatsLabel   = "CHATS"
	untitled     = "Untitled"
)

// relTime formats an age as 4m, 2h, 1d or 3w.
func relTime(t, now time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d/time.Minute))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d/time.Hour))
	case d < 14*24*time.Hour:
		return fmt.Sprintf("%dd", int(d/(24*time.Hour)))
	case d < 365*24*time.Hour:
		return fmt.Sprintf("%dw", int(d/(7*24*time.Hour)))
	}
	return fmt.Sprintf("%dy", int(d/(365*24*time.Hour)))
}

func chatTitle(title string) string {
	title = textutil.SingleLine(title)
	if title == "" {
		return untitled
	}
	return title
}

// sideBox draws the chat list in a rounded box of exactly w x h cells.
func (m *Model) sideBox(w, h int) []string {
	inner := max(w-2, 1)
	focused := m.focus == focusSidebar
	border := m.st.border
	if focused {
		border = m.st.borderFocus
	}
	rows := []string{m.sideHeader(inner)}
	visible := max(h-3, 0) // minus top border, header and bottom border
	if m.filtering && visible > 0 {
		rows = append(rows, m.filterRow(inner))
		visible--
	}
	rows = append(rows, m.sideRows(inner, visible)...)
	for len(rows) < h-2 {
		rows = append(rows, strings.Repeat(" ", inner))
	}
	return frame(rows[:max(h-2, 0)], w, border)
}

func (m *Model) sideHeader(inner int) string {
	left := m.st.dim.Bold(true).Render(" " + chatsLabel)
	right := m.st.newChip.Render(newLabel) + " "
	gap := inner - ansi.StringWidth(left) - ansi.StringWidth(right)
	if gap < 1 {
		return padTo(left, inner)
	}
	return left + strings.Repeat(" ", gap) + right
}

func (m *Model) sideRows(inner, visible int) []string {
	if len(m.chats) == 0 {
		msg := "No chats yet"
		if !m.loaded {
			msg = "Loading chats…"
		}
		out := []string{padTo(" "+m.st.faint.Render(msg), inner)}
		return out[:min(len(out), visible)]
	}
	idx := m.matches()
	if len(idx) == 0 {
		return []string{padTo(" "+m.st.faint.Render("No matches"), inner)}[:min(1, visible)]
	}
	pos := max(slices.Index(idx, m.cursor), 0)
	start := 0
	if pos >= visible && visible > 0 {
		start = pos - visible + 1
	}
	var out []string
	for ; start < len(idx) && len(out) < visible; start++ {
		out = append(out, m.sideRow(idx[start], inner))
	}
	return out
}

// filterRow draws the "/ text" input under the header. An empty filter shows
// a placeholder; text wider than the box shows its end behind a "…".
func (m *Model) filterRow(inner int) string {
	avail := max(inner-4, 1)
	text := m.st.rowTitle.Render(m.filter)
	if m.filter == "" {
		text = m.st.faint.Render(ansi.Truncate("filter…", avail, ""))
	} else if ansi.StringWidth(m.filter) > avail {
		tail := ansi.TruncateLeft(m.filter, ansi.StringWidth(m.filter)-(avail-1), "")
		text = m.st.rowTitle.Render("…" + tail)
	}
	return padTo(" "+m.st.dim.Render("/ ")+text+m.st.dim.Render("▏"), inner)
}

// matches lists the indexes of m.chats whose title contains the filter.
func (m *Model) matches() []int {
	needle := strings.ToLower(m.filter)
	out := make([]int, 0, len(m.chats))
	for i, c := range m.chats {
		if needle == "" || strings.Contains(strings.ToLower(chatTitle(c.Title)), needle) {
			out = append(out, i)
		}
	}
	return out
}

// setFilter updates the filter and moves the selection to the first match.
func (m *Model) setFilter(s string) {
	m.filter, m.filtering = s, true
	if idx := m.matches(); len(idx) > 0 && !slices.Contains(idx, m.cursor) {
		m.cursor = idx[0]
	}
}

func (m *Model) clearFilter() {
	m.filter, m.filtering = "", false
	m.syncCursor()
}

func (m *Model) sideRow(i, inner int) string {
	c := m.chats[i]
	selected := i == m.cursor
	isCur := c.ID == m.current.ID
	age := relTime(c.Updated, m.now())
	titleW := max(inner-5-timeColWidth, 1)
	title := ansi.Truncate(chatTitle(c.Title), titleW, "…")
	pad := strings.Repeat(" ", max(titleW-ansi.StringWidth(title), 0))
	age = strings.Repeat(" ", max(timeColWidth-ansi.StringWidth(age), 0)) + age
	if selected {
		fill := m.st.fill
		return fill.Render(" ") + m.st.selMark.Render("▌") + fill.Render(" ") +
			m.st.selTitle.Render(title) + fill.Render(pad+" ") + m.st.selTime.Render(age) + fill.Render(" ")
	}
	style := m.st.rowTitle
	if isCur {
		style = m.st.rowCur
	}
	return "   " + style.Render(title) + pad + " " + m.st.rowTime.Render(age) + " "
}

func (m *Model) chatIndex(id string) int {
	return slices.IndexFunc(m.chats, func(c ChatInfo) bool { return c.ID == id })
}

// moveCursor moves the sidebar selection.
func (m *Model) moveCursor(delta int) {
	idx := m.matches()
	if len(idx) == 0 {
		return
	}
	pos := slices.Index(idx, m.cursor)
	if pos < 0 {
		pos = 0
	}
	m.cursor = idx[min(max(pos+delta, 0), len(idx)-1)]
}

// syncCursor puts the selection on the open chat and, while a filter is
// active, keeps it on a visible match so Enter always has something to open.
func (m *Model) syncCursor() {
	if i := m.chatIndex(m.current.ID); i >= 0 {
		m.cursor = i
	}
	m.cursor = min(max(m.cursor, 0), max(len(m.chats)-1, 0))
	if m.filtering {
		if idx := m.matches(); len(idx) > 0 && !slices.Contains(idx, m.cursor) {
			m.cursor = idx[0]
		}
	}
}
