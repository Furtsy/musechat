package tui

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Furtsy/musechat/internal/textutil"
)

const (
	maxFindResults = 10
	maxCopyBytes   = 100 << 10

	noCodeBlockNote      = "No fenced code block in the latest Muse reply."
	codeTooLargeNote     = "that code block is too large to copy (over 100 KiB)"
	copiedNote           = "Copied the last code block to the clipboard."
	osc52UnavailableNote = "Clipboard copy needs OSC 52 or a clipboard tool (wl-copy, xclip, xsel, pbcopy)"
	noExportNote         = "this backend cannot export chats"

	usageCopy         = "usage: /copy [N|all]"
	noReplyNote       = "No Muse reply to copy yet."
	copiedReplyNote   = "Copied the last reply to the clipboard."
	replyTooLargeNote = "that reply is too large to copy (over 100 KiB)"
	clipboardTimeout  = 2 * time.Second
)

// findMessage lists messages of the open chat that contain text
// (case-insensitive), or a note saying nothing matched.
func findMessage(msgs []Message, text string) string {
	needle := strings.ToLower(strings.TrimSpace(text))
	var matches []string
	for i, msg := range msgs {
		if msg.Role != RoleUser && msg.Role != RoleMuse {
			continue
		}
		if !strings.Contains(strings.ToLower(msg.Text), needle) {
			continue
		}
		who := "Muse"
		if msg.Role == RoleUser {
			who = "You"
		}
		matches = append(matches, fmt.Sprintf("%d. %s: %s", i+1, who, clipLine(msg.Text, 120)))
		if len(matches) == maxFindResults {
			break
		}
	}
	if len(matches) == 0 {
		return "No matches for " + textutil.Safe(text) + "."
	}
	return "Matches:\n" + strings.Join(matches, "\n")
}

// find lists messages of the open chat that contain text (case-insensitive).
// It only searches what is already loaded; /history reloads first.
func (m *Model) find(text string) {
	m.addMessage(RoleInfo, findMessage(m.msgs, text))
}

func clipLine(text string, limit int) string {
	line := textutil.SingleLine(text)
	runes := []rune(line)
	if len(runes) <= limit {
		return line
	}
	return string(runes[:limit-1]) + "…"
}

// latestMuseText returns the newest Muse reply.
func latestMuseText(msgs []Message) (string, bool) {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == RoleMuse {
			return msgs[i].Text, true
		}
	}
	return "", false
}

// resolveCopy picks what /copy puts on the clipboard. "/copy" is "/copy 1":
// the last non-empty code block of the newest Muse reply; N counts blocks
// from the end of that reply; "all" copies the whole reply. When text is
// empty, note says why and isErr tells whether it is an error or just
// information; otherwise note is the success message.
func resolveCopy(msgs []Message, args []string) (text, note string, isErr bool) {
	n := 1
	switch {
	case len(args) > 1:
		return "", usageCopy, true
	case len(args) == 1 && args[0] == "all":
		reply, ok := latestMuseText(msgs)
		if !ok || strings.TrimSpace(reply) == "" {
			return "", noReplyNote, false
		}
		return checkCopySize(strings.TrimSpace(reply), copiedReplyNote, replyTooLargeNote)
	case len(args) == 1:
		v, err := strconv.Atoi(args[0])
		if err != nil || v < 1 {
			return "", usageCopy, true
		}
		n = v
	}
	reply, _ := latestMuseText(msgs)
	blocks := codeBlocks(reply)
	if len(blocks) == 0 {
		return "", noCodeBlockNote, false
	}
	if n > len(blocks) {
		return "", "The latest Muse reply has only " + pluralBlocks(len(blocks)) + ".", true
	}
	note = copiedNote
	if n > 1 {
		note = fmt.Sprintf("Copied code block %d from the end to the clipboard.", n)
	}
	return checkCopySize(blocks[len(blocks)-n], note, codeTooLargeNote)
}

func pluralBlocks(n int) string {
	if n == 1 {
		return "1 code block"
	}
	return fmt.Sprintf("%d code blocks", n)
}

func checkCopySize(text, ok, tooLarge string) (string, string, bool) {
	if len(text) > maxCopyBytes {
		return "", tooLarge, true
	}
	return text, ok, false
}

// copyLastCode copies what /copy asks for. It writes OSC 52 (the terminal
// must allow it) and also tries a local clipboard tool; nothing is sent
// anywhere else.
func (m *Model) copyLastCode(args []string) tea.Cmd {
	text, note, isErr := resolveCopy(m.msgs, args)
	if text == "" {
		role := RoleInfo
		if isErr {
			role = RoleError
		}
		m.addMessage(role, note)
		return nil
	}
	return tea.Exec(&oscCommand{seq: osc52(text)}, func(err error) tea.Msg {
		return oscMsg{err: err, text: text, note: note}
	})
}

// onOSC runs after OSC 52 was written: it tries the local clipboard tool and
// reports the combined result as a copyDoneMsg.
func onOSC(msg oscMsg) tea.Cmd {
	return func() tea.Msg {
		return copyDoneMsg{note: msg.note, oscErr: msg.err, sysErr: systemCopy(msg.text)}
	}
}

// onCopyDone shows success only when OSC 52 was emitted or a clipboard tool
// worked.
func (m *Model) onCopyDone(msg copyDoneMsg) {
	if msg.oscErr == nil || msg.sysErr == nil {
		m.addMessage(RoleInfo, msg.note)
		return
	}
	m.addMessage(RoleError, osc52UnavailableNote)
}

var errNoClipboardTool = errors.New("no clipboard tool found (wl-copy, xclip, xsel, pbcopy)")

// clipboardTools are the local clipboard writers, tried in order.
var clipboardTools = [][]string{{"wl-copy"}, {"xclip", "-selection", "clipboard"}, {"xsel", "-b"}, {"pbcopy"}}

// systemCopy writes text to the first working local clipboard tool. It is a
// variable so tests can stub it.
var systemCopy = func(text string) error {
	for _, tool := range clipboardTools {
		path, err := exec.LookPath(tool[0])
		if err != nil {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), clipboardTimeout)
		cmd := exec.CommandContext(ctx, path, tool[1:]...)
		cmd.Stdin = strings.NewReader(text)
		err = cmd.Run()
		cancel()
		if err == nil {
			return nil
		}
	}
	return errNoClipboardTool
}

// codeBlocks returns every non-empty ```-fenced block, without fence lines.
func codeBlocks(text string) []string {
	var blocks, current []string
	in := false
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			if in && len(current) > 0 {
				blocks = append(blocks, strings.Join(current, "\n"))
			}
			current = nil
			in = !in
			continue
		}
		if in {
			current = append(current, line)
		}
	}
	return blocks
}

type oscMsg struct {
	err        error
	text, note string
}

type copyDoneMsg struct {
	note           string
	oscErr, sysErr error
}

// oscCommand writes the clipboard sequence after Bubble Tea has released the
// terminal, so it works while the alternate screen is active.
type oscCommand struct {
	seq string
	out io.Writer
}

func (c *oscCommand) Run() error {
	_, err := io.WriteString(c.out, c.seq)
	return err
}

func (c oscCommand) SetStdin(io.Reader)     {}
func (c *oscCommand) SetStdout(w io.Writer) { c.out = w }
func (c oscCommand) SetStderr(io.Writer)    {}

func osc52(text string) string {
	return "\x1b]52;c;" + base64.StdEncoding.EncodeToString([]byte(text)) + "\x07"
}

// exportOutcome saves the open chat through the backend's optional
// chatExporter capability.
func exportOutcome(be Backend) Outcome {
	exporter, ok := be.(chatExporter)
	if !ok {
		return Outcome{Err: errors.New(noExportNote)}
	}
	path, err := exporter.ExportChat()
	if err != nil {
		return Outcome{Err: err}
	}
	return Outcome{Lines: []string{"Exported to " + path}}
}

// exportChat saves the open chat to the default export folder through the
// backend, in the background so the UI keeps drawing.
func (m *Model) exportChat() tea.Cmd {
	if _, ok := m.be.(chatExporter); !ok {
		m.addMessage(RoleError, noExportNote)
		return nil
	}
	return tea.Batch(m.beginBusy(), func() tea.Msg {
		return commandMsg{out: exportOutcome(m.be)}
	})
}
