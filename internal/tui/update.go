package tui

import (
	"context"
	"errors"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Furtsy/musechat/internal/textutil"
)

type (
	spinMsg struct{}
	initMsg struct {
		chats   []ChatInfo
		current ChatInfo
		msgs    []Message
		err     error
	}
	openedMsg struct {
		chat    ChatInfo
		msgs    []Message
		err     error
		histErr error
	}
	partialMsg struct{ text string }
	replyMsg   struct {
		text string
		err  error
	}
	commandMsg   struct{ out Outcome }
	refreshedMsg struct {
		chats   []ChatInfo
		current ChatInfo
		err     error
	}
	execMsg struct {
		out Outcome
		err error
	}
)

// Update implements tea.Model.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	cmd := m.update(msg)
	m.syncConv()
	if title := m.titleCmd(); title != nil {
		cmd = tea.Batch(cmd, title)
	}
	return m, cmd
}

func (m *Model) update(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.SetSize(msg.Width, msg.Height)
	case tea.KeyMsg:
		return m.handleKey(msg)
	case tea.MouseMsg:
		m.handleMouse(msg)
	case spinMsg:
		return m.onSpin()
	case initMsg:
		m.onInit(msg)
	case openedMsg:
		m.onOpened(msg)
	case partialMsg:
		return m.onPartial(msg)
	case replyMsg:
		m.onReply(msg)
	case commandMsg:
		return m.onCommand(msg.out)
	case refreshedMsg:
		m.onRefreshed(msg)
		return nil
	case execMsg:
		return m.onExec(msg)
	case oscMsg:
		return onOSC(msg)
	case copyDoneMsg:
		m.onCopyDone(msg)
		return nil
	default:
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(msg)
		return cmd
	}
	return nil
}

func (m *Model) onSpin() tea.Cmd {
	if !m.busy {
		return nil
	}
	m.spin++
	return tick()
}

// beginBusy marks a background call in flight and starts the spinner clock.
func (m *Model) beginBusy() tea.Cmd {
	wasBusy := m.busy
	m.busy = true
	if wasBusy {
		return nil
	}
	return tick()
}

func (m *Model) handleMouse(msg tea.MouseMsg) {
	l := m.layout()
	var delta int
	switch msg.Button {
	case tea.MouseButtonWheelUp:
		delta = -1
	case tea.MouseButtonWheelDown:
		delta = 1
	default:
		return
	}
	if l.side && msg.X < l.sideW {
		m.moveCursor(delta)
		return
	}
	m.scrollBy(delta * wheelStep)
}

// loadInitial fetches the chat list and, when the current chat already
// exists, its history.
func (m *Model) loadInitial() tea.Cmd {
	be := m.be
	return func() tea.Msg {
		chats, err := be.Chats()
		current := be.Current()
		out := initMsg{chats: chats, current: current, err: err}
		for _, c := range chats {
			if c.ID == current.ID {
				out.msgs, out.err = be.History()
				if out.err == nil {
					out.err = err
				}
				break
			}
		}
		return out
	}
}

func (m *Model) onInit(msg initMsg) {
	m.busy, m.loaded = false, true
	m.chats, m.current, m.msgs = msg.chats, msg.current, msg.msgs
	m.conv = convState{follow: true, dirty: true}
	m.syncCursor()
	if msg.err != nil {
		m.addMessage(RoleError, "Could not load chats: "+msg.err.Error())
	}
}

func (m *Model) openChat(target string) tea.Cmd {
	be := m.be
	cmd := m.beginBusy()
	return tea.Batch(cmd, func() tea.Msg {
		chat, err := be.Open(target)
		if err != nil {
			return openedMsg{err: err}
		}
		msgs, histErr := be.History()
		return openedMsg{chat: chat, msgs: msgs, histErr: histErr}
	})
}

// reloadHistory refetches the current chat; it reuses openedMsg.
func (m *Model) reloadHistory() tea.Cmd {
	be := m.be
	cmd := m.beginBusy()
	return tea.Batch(cmd, func() tea.Msg {
		msgs, err := be.History()
		return openedMsg{chat: be.Current(), msgs: msgs, histErr: err}
	})
}

// refreshChats reloads the chat list and current chat after a chat mutation.
func (m *Model) refreshChats() tea.Cmd {
	be := m.be
	cmd := m.beginBusy()
	return tea.Batch(cmd, func() tea.Msg {
		chats, err := be.Chats()
		return refreshedMsg{chats: chats, current: be.Current(), err: err}
	})
}

func (m *Model) onRefreshed(msg refreshedMsg) {
	m.busy = false
	if msg.err != nil {
		m.addMessage(RoleError, "Could not load chats: "+msg.err.Error())
	} else {
		m.chats = msg.chats
	}
	switched := msg.current.ID != m.current.ID
	m.current = msg.current
	if switched {
		// Delete starts a fresh chat: clear the conversation of the old one.
		m.msgs, m.stream = nil, -1
		m.conv = convState{follow: true, dirty: true}
	}
	m.syncCursor()
}

func (m *Model) onOpened(msg openedMsg) {
	m.busy = false
	if msg.err != nil {
		m.addMessage(RoleError, msg.err.Error())
		return
	}
	m.current, m.msgs, m.stream = msg.chat, msg.msgs, -1
	m.conv = convState{follow: true, dirty: true}
	m.upsertChat(msg.chat, false)
	m.focusSidebar(false)
	if msg.histErr != nil {
		m.addMessage(RoleError, "Could not load history: "+msg.histErr.Error())
	}
}

// upsertChat keeps the list in step with the open chat without a refetch.
func (m *Model) upsertChat(c ChatInfo, touch bool) {
	i := m.chatIndex(c.ID)
	if i < 0 {
		m.chats = append([]ChatInfo{c}, m.chats...)
	} else if touch {
		c.Title = m.chats[i].Title
		if c.Title == "" || c.Title == "New chat" {
			c.Title = firstLine(m.firstUserText(), 40)
		}
		c.Updated = m.now()
		m.chats = append(m.chats[:i], m.chats[i+1:]...)
		m.chats = append([]ChatInfo{c}, m.chats...)
	}
	m.syncCursor()
}

func (m *Model) firstUserText() string {
	for _, msg := range m.msgs {
		if msg.Role == RoleUser {
			return msg.Text
		}
	}
	return ""
}

func firstLine(s string, n int) string {
	s = textutil.SingleLine(s)
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// send starts a reply: partial text arrives as partialMsg, the end as
// replyMsg, both through one channel.
func (m *Model) send(text string) tea.Cmd {
	m.addMessage(RoleUser, text)
	m.conv.follow = true
	ctx, cancel := context.WithCancel(context.Background())
	ch := make(chan tea.Msg, 32)
	m.pending = &pending{cancel: cancel, ch: ch}
	m.stream = -1
	be := m.be
	go func() {
		reply, err := be.Send(ctx, text, func(p string) {
			select {
			case ch <- partialMsg{text: p}:
			case <-ctx.Done():
			}
		})
		ch <- replyMsg{text: reply, err: err}
	}()
	return tea.Batch(m.beginBusy(), waitFor(ch))
}

func waitFor(ch <-chan tea.Msg) tea.Cmd {
	return func() tea.Msg { return <-ch }
}

func (m *Model) onPartial(msg partialMsg) tea.Cmd {
	if m.pending == nil {
		return nil
	}
	if text := strings.TrimSpace(msg.text); text != "" {
		if m.stream < 0 {
			m.msgs = append(m.msgs, Message{Role: RoleMuse, At: m.now()})
			m.stream = len(m.msgs) - 1
		}
		m.msgs[m.stream].Text = text
		m.touchConv()
	}
	return waitFor(m.pending.ch)
}

func (m *Model) onReply(msg replyMsg) {
	if m.pending != nil {
		m.pending.cancel()
	}
	m.pending, m.busy = nil, false
	reply := strings.TrimSpace(msg.text)
	switch {
	case errors.Is(msg.err, context.Canceled):
		m.addMessage(RoleInfo, "Canceled.")
	case msg.err != nil:
		m.addMessage(RoleError, msg.err.Error())
	case m.stream >= 0 && reply != "":
		m.msgs[m.stream].Text = reply
	case reply != "":
		m.addMessage(RoleMuse, reply)
	}
	m.stream = -1
	m.touchConv()
	m.current = m.be.Current()
	m.upsertChat(m.current, true)
}
