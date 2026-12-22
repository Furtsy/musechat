package tui

import (
	"strings"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

const placeholder = "Message your Muse"

func newInput(st *styles) textarea.Model {
	in := textarea.New()
	in.Prompt = ""
	in.ShowLineNumbers = false
	in.Placeholder = placeholder
	in.CharLimit = 0
	in.MaxHeight = 0 // the box shows maxInput rows; the text itself is not capped
	in.KeyMap.InsertNewline = key.NewBinding(key.WithKeys("alt+enter", "ctrl+j"))
	plain := lipgloss.NewStyle()
	in.FocusedStyle = textarea.Style{
		Base:        plain,
		CursorLine:  st.text,
		Text:        st.text,
		Placeholder: st.faint,
		Prompt:      plain,
		EndOfBuffer: plain,
	}
	in.BlurredStyle = in.FocusedStyle
	in.BlurredStyle.CursorLine = st.dim
	in.BlurredStyle.Text = st.dim
	in.Focus()
	return in
}

// fitInput sizes the textarea to the pane and to its content.
func (m *Model) fitInput() {
	l := m.layout()
	m.input.SetWidth(max(l.inputInner, 1))
	m.input.SetHeight(l.inputRows)
}

// inputRowsFor is the number of screen rows the text needs at the given
// inner width, counting soft-wrapped lines, up to maxInput.
func (m *Model) inputRowsFor(inner int) int {
	inner = max(inner, 1)
	rows := 0
	for _, line := range strings.Split(m.input.Value(), "\n") {
		rows += max((ansi.StringWidth(line)+inner)/inner, 1)
	}
	return min(max(rows, 1), maxInput)
}

// inputHistory remembers what was sent so Up/Down can recall it.
type inputHistory struct {
	items []string
	pos   int // len(items) when not browsing
	draft string
}

// load replaces the remembered items with saved ones, newest last.
func (h *inputHistory) load(items []string) {
	h.items = append([]string(nil), items...)
	h.pos = len(h.items)
}

// push adds text unless it repeats the last entry, and reports whether it
// was added.
func (h *inputHistory) push(text string) bool {
	added := false
	if text != "" && (len(h.items) == 0 || h.items[len(h.items)-1] != text) {
		h.items = append(h.items, text)
		added = true
	}
	h.pos = len(h.items)
	return added
}

func (h *inputHistory) browsing() bool { return h.pos < len(h.items) }

// step moves through the history; it returns the text to show and whether
// anything changed.
func (h *inputHistory) step(delta int, current string) (string, bool) {
	if len(h.items) == 0 {
		return "", false
	}
	next := h.pos + delta
	if next < 0 || next > len(h.items) || (delta > 0 && !h.browsing()) {
		return "", false
	}
	if !h.browsing() {
		h.draft = current
	}
	h.pos = next
	if h.pos == len(h.items) {
		return h.draft, true
	}
	return h.items[h.pos], true
}

// slashMenu is the floating command list above the input.
type slashMenu struct {
	items    []SlashCommand
	selected int
	last     string
}

func (s *slashMenu) open() bool { return len(s.items) > 0 }

func (s *slashMenu) close() { s.items = nil }

// refresh recomputes the matches for the current input value.
func (s *slashMenu) refresh(value string) {
	candidates, target := SlashCommands, value
	switch {
	case strings.HasPrefix(value, "/account "):
		candidates = AccountSlashCommands
	case !strings.HasPrefix(value, "/") || strings.ContainsAny(value, " \t\n"):
		s.items, s.selected, s.last = nil, 0, value
		return
	}
	if value != s.last {
		s.selected, s.last = 0, value
	}
	s.items = s.items[:0:0]
	for _, c := range candidates {
		if strings.HasPrefix(c.Name, target) {
			s.items = append(s.items, c)
		}
	}
	if s.selected >= len(s.items) {
		s.selected = 0
	}
}

func (s *slashMenu) move(delta int) {
	if n := len(s.items); n > 0 {
		s.selected = (s.selected + delta + n) % n
	}
}

func (s *slashMenu) choice() string { return s.items[s.selected].Name }

// complete puts the selected command into the input.
func (m *Model) completeMenu() {
	name := m.menu.choice()
	if needsArgument(name) {
		name += " "
	}
	m.input.SetValue(name)
	m.input.CursorEnd()
	m.menu.close()
	m.menu.last = name
	m.fitInput()
}
