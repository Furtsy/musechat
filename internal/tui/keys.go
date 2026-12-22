package tui

import (
	"slices"

	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/Furtsy/musechat/internal/textutil"
)

type keyMap struct {
	send, sidebar, toggle, newChat, help, quit key.Binding
	pageUp, pageDown, halfUp, halfDown, back   key.Binding
	up, down, newInSide, open                  key.Binding
}

var keys = keyMap{
	send:      key.NewBinding(key.WithKeys("enter")),
	sidebar:   key.NewBinding(key.WithKeys("tab")),
	toggle:    key.NewBinding(key.WithKeys("ctrl+b")),
	newChat:   key.NewBinding(key.WithKeys("ctrl+n")),
	help:      key.NewBinding(key.WithKeys("f1")),
	quit:      key.NewBinding(key.WithKeys("ctrl+c")),
	pageUp:    key.NewBinding(key.WithKeys("pgup")),
	pageDown:  key.NewBinding(key.WithKeys("pgdown")),
	halfUp:    key.NewBinding(key.WithKeys("ctrl+u")),
	halfDown:  key.NewBinding(key.WithKeys("ctrl+d")),
	back:      key.NewBinding(key.WithKeys("esc")),
	up:        key.NewBinding(key.WithKeys("up", "k")),
	down:      key.NewBinding(key.WithKeys("down", "j")),
	newInSide: key.NewBinding(key.WithKeys("n", "+")),
	open:      key.NewBinding(key.WithKeys("enter")),
}

func (m *Model) handleKey(msg tea.KeyMsg) tea.Cmd {
	if key.Matches(msg, keys.quit) {
		return m.quit()
	}
	if m.showHelp {
		if key.Matches(msg, keys.back, keys.help, keys.send) {
			m.showHelp = false
		}
		return nil
	}
	if handled := m.globalKey(msg); handled {
		return nil
	}
	if key.Matches(msg, keys.newChat) {
		return m.newChat()
	}
	if key.Matches(msg, keys.toggle) {
		m.toggleSidebar()
		return nil
	}
	if m.focus == focusSidebar {
		return m.sidebarKey(msg)
	}
	return m.inputKey(msg)
}

// globalKey handles the keys that scroll or open help in every focus state.
func (m *Model) globalKey(msg tea.KeyMsg) bool {
	switch {
	case key.Matches(msg, keys.help):
		m.showHelp = true
	case key.Matches(msg, keys.pageUp):
		m.page(-1, false)
	case key.Matches(msg, keys.pageDown):
		m.page(1, false)
	case key.Matches(msg, keys.halfUp):
		m.page(-1, true)
	case key.Matches(msg, keys.halfDown):
		m.page(1, true)
	default:
		return false
	}
	return true
}

func (m *Model) quit() tea.Cmd {
	if m.pending != nil {
		m.pending.cancel()
	}
	return tea.Quit
}

// toggleSidebar hides the list on wide screens and opens the overlay on
// narrow ones.
func (m *Model) toggleSidebar() {
	if m.w < wideMin {
		m.focusSidebar(!m.overlay)
		return
	}
	m.sideOff = !m.sideOff
	if m.sideOff {
		m.focusSidebar(false)
	}
}

func (m *Model) focusSidebar(on bool) {
	if on {
		m.overlay = m.w < wideMin
		m.sideOff = false
		m.focus = focusSidebar
		m.input.Blur()
		m.syncCursor()
		return
	}
	m.focus = focusInput
	m.overlay = false
	m.filter, m.filtering = "", false
	m.syncCursor()
	m.input.Focus()
}

func (m *Model) sidebarKey(msg tea.KeyMsg) tea.Cmd {
	if cmd, ok := m.filterKey(msg); ok {
		return cmd
	}
	switch {
	case key.Matches(msg, keys.back, keys.sidebar):
		m.focusSidebar(false)
	case key.Matches(msg, keys.up):
		m.moveCursor(-1)
	case key.Matches(msg, keys.down):
		m.moveCursor(1)
	case key.Matches(msg, keys.newInSide):
		return m.newChat()
	case key.Matches(msg, keys.open):
		return m.openSelected()
	}
	return nil
}

// filterKey handles the sidebar title filter: only "/" starts it, so n, +,
// j, k and every other key keep their normal meaning until then. Once active
// every printable key edits it. Esc clears, Enter opens the selected match,
// arrows still move.
func (m *Model) filterKey(msg tea.KeyMsg) (tea.Cmd, bool) {
	if !m.filtering {
		if msg.Type == tea.KeyRunes && !msg.Alt && string(msg.Runes) == "/" {
			m.setFilter("")
			return nil, true
		}
		return nil, false
	}
	switch {
	case key.Matches(msg, keys.back):
		m.clearFilter()
	case key.Matches(msg, keys.sidebar):
		return nil, false
	case msg.Type == tea.KeyUp:
		m.moveCursor(-1)
	case msg.Type == tea.KeyDown:
		m.moveCursor(1)
	case key.Matches(msg, keys.open):
		if !slices.Contains(m.matches(), m.cursor) {
			return nil, true
		}
		return m.openSelected(), true
	case msg.Type == tea.KeyBackspace:
		if r := []rune(m.filter); len(r) > 0 {
			m.setFilter(string(r[:len(r)-1]))
		}
	case msg.Type == tea.KeyRunes && !msg.Alt:
		m.setFilter(m.filter + textutil.SingleLine(string(msg.Runes)))
	case msg.Type == tea.KeySpace:
		m.setFilter(m.filter + " ")
	}
	return nil, true
}

func (m *Model) inputKey(msg tea.KeyMsg) tea.Cmd {
	switch {
	case key.Matches(msg, keys.back):
		return m.escape()
	case msg.Type == tea.KeyUp, msg.Type == tea.KeyDown:
		if m.arrowKey(msg) {
			return nil
		}
	case key.Matches(msg, keys.sidebar):
		if m.menu.open() {
			m.completeMenu()
			return nil
		}
		m.focusSidebar(true)
		return nil
	case key.Matches(msg, keys.send):
		return m.submit()
	}
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	m.menu.refresh(m.input.Value())
	m.fitInput()
	return cmd
}

// escape closes the menu first, then cancels a running reply.
func (m *Model) escape() tea.Cmd {
	switch {
	case m.menu.open():
		m.menu.close()
	case m.pending != nil:
		m.pending.cancel()
	}
	return nil
}

// arrowKey routes Up/Down to the menu or the input history and reports
// whether it consumed the key.
func (m *Model) arrowKey(msg tea.KeyMsg) bool {
	delta := 1
	if msg.Type == tea.KeyUp {
		delta = -1
	}
	if m.menu.open() {
		m.menu.move(delta)
		return true
	}
	single := m.input.LineCount() == 1
	if !single || (m.input.Value() != "" && !m.history.browsing()) {
		return false
	}
	text, ok := m.history.step(delta, m.input.Value())
	if ok {
		m.input.SetValue(text)
		m.input.CursorEnd()
		m.menu.refresh(text)
		m.fitInput()
	}
	return ok
}
