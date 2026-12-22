package tui

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

const (
	busyCommand = "Muse is busy with the previous request. Try again when it settles."
	busyReply   = "Muse is still answering the previous message."

	noRetryNote = "Nothing to retry: this chat has no message of yours yet."

	retryPlainNote = "/retry is only available in the full-screen UI; resend your message instead."

	usageOpen = "usage: /open <number|session-id>"
	usageFind = "usage: /find <text>"
)

// parseSlash splits a slash-prefixed line into the command name and arguments.
// It returns ok=false for input that is not a named slash command.
func parseSlash(text string) (name string, args []string, ok bool) {
	text = strings.TrimSpace(text)
	if !strings.HasPrefix(text, "/") {
		return "", nil, false
	}
	parts := strings.Fields(strings.TrimPrefix(text, "/"))
	if len(parts) == 0 {
		return "", nil, false
	}
	return parts[0], parts[1:], true
}

func unknownCommand(name string) string {
	return "Unknown command /" + name + ". Try /help."
}

// helpMarkdown is the /help card, built from the single command list.
func helpMarkdown() string {
	var b strings.Builder
	b.WriteString("**Commands**\n")
	for _, c := range SlashCommands {
		b.WriteString("- `" + c.Name + "`  " + c.Desc + "\n")
	}
	b.WriteString("\nTab completes slash commands. Just type a message to talk to Muse. F1 lists the keys.")
	return b.String()
}

func allowedWhileBusy(text string) bool {
	if !strings.HasPrefix(text, "/") {
		return false
	}
	first, _, _ := strings.Cut(text, " ")
	switch strings.TrimPrefix(first, "/") {
	case "", "help", "exit", "quit":
		return true
	}
	return false
}

// submit sends the input as a message or runs it as a slash command.
func (m *Model) submit() tea.Cmd {
	text := strings.TrimSpace(m.input.Value())
	if text == "" {
		return nil
	}
	if m.menu.open() && !isListedCommand(text) {
		if needsArgument(m.menu.choice()) {
			m.completeMenu()
			return nil
		}
		text = m.menu.choice()
	}
	if m.busy && !allowedWhileBusy(text) {
		note := busyReply
		if strings.HasPrefix(text, "/") || m.pending == nil {
			note = busyCommand
		}
		m.addMessage(RoleInfo, note)
		return nil
	}
	m.input.Reset()
	m.menu.close()
	m.menu.last = ""
	if m.history.push(text) {
		m.saveHistory(text)
	}
	m.fitInput()
	switch {
	case text == "/" || text == "?":
		m.addMessage(RoleHelp, helpMarkdown())
		return nil
	case strings.HasPrefix(text, "/"):
		return m.slash(text)
	}
	return m.send(text)
}

func isListedCommand(text string) bool {
	for _, c := range SlashCommands {
		if c.Name == text {
			return true
		}
	}
	return false
}

func (m *Model) slash(text string) tea.Cmd {
	name, args, ok := parseSlash(text)
	if !ok {
		m.addMessage(RoleHelp, helpMarkdown())
		return nil
	}
	switch name {
	case "help":
		m.addMessage(RoleHelp, helpMarkdown())
	case "exit", "quit":
		return m.quit()
	case "new":
		return m.newChat()
	case "chats":
		m.focusSidebar(true)
	case "open":
		if len(args) == 0 {
			m.addMessage(RoleError, usageOpen)
			return nil
		}
		return m.openChat(args[0])
	case "rename":
		if len(args) == 0 {
			m.addMessage(RoleError, UsageRename)
			return nil
		}
		return m.runCommand("rename", args)
	case "pin", "unpin", "archive", "unarchive":
		return m.runCommand(name, args)
	case "delete":
		if len(args) != 1 || args[0] != "--yes" {
			m.addMessage(RoleError, UsageDelete)
			return nil
		}
		return m.runCommand("delete", []string{"--yes"})
	case "search":
		if len(args) == 0 {
			m.addMessage(RoleError, UsageSearch)
			return nil
		}
		return m.runCommand("search", args)
	case "history":
		return m.reloadHistory()
	case "find":
		if len(args) == 0 {
			m.addMessage(RoleError, usageFind)
			return nil
		}
		m.find(strings.Join(args, " "))
	case "retry", "regen":
		return m.retry()
	case "copy":
		return m.copyLastCode(args)
	case "export":
		return m.exportChat()
	case "status":
		return m.runCommand("status", nil)
	case "accounts":
		return m.runCommand("account", []string{"list"})
	case "account":
		if len(args) == 0 {
			args = []string{"list"}
		}
		return m.runCommand("account", args)
	default:
		m.addMessage(RoleError, unknownCommand(name))
	}
	return nil
}

// retry resends the last user message of the open chat for a fresh answer.
func (m *Model) retry() tea.Cmd {
	if m.busy || m.pending != nil {
		m.addMessage(RoleInfo, busyCommand)
		return nil
	}
	text := lastUserText(m.msgs)
	if text == "" {
		m.addMessage(RoleInfo, noRetryNote)
		return nil
	}
	return m.send(text)
}

func lastUserText(msgs []Message) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == RoleUser {
			return msgs[i].Text
		}
	}
	return ""
}

func (m *Model) runCommand(name string, args []string) tea.Cmd {
	be := m.be
	return tea.Batch(m.beginBusy(), func() tea.Msg {
		return commandMsg{out: be.Command(name, args)}
	})
}

func (m *Model) onCommand(out Outcome) tea.Cmd {
	m.busy = false
	if out.Err != nil {
		m.addMessage(RoleError, out.Err.Error())
	}
	if len(out.Lines) > 0 {
		m.addMessage(RoleInfo, strings.Join(out.Lines, "\n"))
	}
	if out.Exec != nil {
		return tea.ExecProcess(out.Exec, func(err error) tea.Msg { return execMsg{out: out, err: err} })
	}
	if out.Quit {
		m.finish(out)
		return m.quit()
	}
	if out.Refresh {
		return m.refreshChats()
	}
	return nil
}

func (m *Model) onExec(msg execMsg) tea.Cmd {
	if msg.err != nil {
		m.addMessage(RoleError, msg.err.Error())
		return nil
	}
	m.finish(msg.out)
	return m.quit()
}

func (m *Model) finish(out Outcome) {
	m.result = Result{StateChanged: out.StateChanged, Message: out.Message}
	if out.Exec != nil {
		m.result.StateChanged = true
	}
}

// newChat starts an empty chat locally; the server learns about it on the
// first message.
func (m *Model) newChat() tea.Cmd {
	if m.busy {
		m.addMessage(RoleInfo, busyCommand)
		return nil
	}
	chat := m.be.NewChat()
	m.current, m.msgs, m.stream = chat, nil, -1
	m.conv = convState{follow: true, dirty: true}
	m.upsertChat(chat, false)
	m.focusSidebar(false)
	return nil
}

func (m *Model) openSelected() tea.Cmd {
	if m.cursor < 0 || m.cursor >= len(m.chats) {
		return nil
	}
	chat := m.chats[m.cursor]
	if chat.ID == m.current.ID {
		m.focusSidebar(false)
		return nil
	}
	if m.busy {
		m.addMessage(RoleInfo, busyCommand)
		return nil
	}
	return m.openChat(chat.ID)
}
