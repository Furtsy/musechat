package tui

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/term"

	"github.com/Furtsy/musechat/internal/textutil"
)

// PlainREPL runs the line-mode REPL's slash commands against a Backend. It
// reuses the full-screen UI's parser and command helpers so both front ends
// offer the same commands and messages. Output goes to Out and errors go to
// ErrOut.
type PlainREPL struct {
	Backend Backend
	Theme   *Theme
	Out     io.Writer
	ErrOut  io.Writer
	// HistoryPath is the shared persisted input-history file. NewPlainREPL
	// points it at <state>/tui-history; set it to "" to disable persistence.
	HistoryPath string
	// NoHistory disables persisted input history even when HistoryPath is set.
	NoHistory bool
	// StdinIsTTY reports whether stdin is an interactive terminal. Callers
	// set it from their real stdin; the zero value is the safe non-TTY mode
	// that refuses destructive account commands.
	StdinIsTTY bool
	// OutIsTTY reports whether Out is an interactive terminal that can receive
	// OSC 52 clipboard escapes. NewPlainREPL detects it for *os.File outputs.
	OutIsTTY bool

	history      inputHistory
	histLoaded   bool
	stateChanged bool
}

// NewPlainREPL builds a line-mode REPL handler. A nil theme prints without
// colour; nil writers default to os.Stdout and os.Stderr.
func NewPlainREPL(be Backend, theme *Theme, out, errOut io.Writer) *PlainREPL {
	if theme == nil {
		theme = &Theme{}
	}
	if out == nil {
		out = os.Stdout
	}
	if errOut == nil {
		errOut = os.Stderr
	}
	return &PlainREPL{
		Backend:     be,
		Theme:       theme,
		Out:         out,
		ErrOut:      errOut,
		HistoryPath: defaultHistoryPath(),
		OutIsTTY:    writerIsTerminal(out),
	}
}

// writerIsTerminal reports whether w is an interactive terminal file.
func writerIsTerminal(w io.Writer) bool {
	file, ok := w.(*os.File)
	return ok && term.IsTerminal(int(file.Fd()))
}

// StateChanged reports whether a slash command or child process changed the
// account/state file during this REPL session.
func (p *PlainREPL) StateChanged() bool { return p.stateChanged }

func (p *PlainREPL) outW() io.Writer {
	if p.Out != nil {
		return p.Out
	}
	return io.Discard
}

func (p *PlainREPL) errW() io.Writer {
	if p.ErrOut != nil {
		return p.ErrOut
	}
	return p.outW()
}

func (p *PlainREPL) printf(format string, args ...any) {
	_, _ = fmt.Fprintf(p.outW(), format, args...)
}

func (p *PlainREPL) println(line string) {
	_, _ = fmt.Fprintln(p.outW(), line)
}

func (p *PlainREPL) fail(err error) {
	_, _ = fmt.Fprintf(p.errW(), "error: %s\n", textutil.Safe(err.Error()))
}

// RecordInput remembers one input line in the shared history file. Call it
// for ordinary messages too, not only slash commands.
func (p *PlainREPL) RecordInput(text string) {
	text = strings.TrimSpace(text)
	if text == "" || p.NoHistory || p.HistoryPath == "" || historyDisabledByEnv() {
		return
	}
	if !p.histLoaded {
		p.history.load(readHistoryFile(p.HistoryPath, maxHistoryEntries))
		p.histLoaded = true
	}
	if p.history.push(text) {
		_ = appendHistoryFile(p.HistoryPath, text, maxHistoryEntries)
	}
}

// HandleSlash parses and runs one slash-command line, writing its output. It
// reports whether the REPL should exit.
func (p *PlainREPL) HandleSlash(text string) (quit bool) {
	text = strings.TrimSpace(text)
	if text == "" {
		return false
	}
	p.RecordInput(text)
	if text == "/" || text == "?" {
		p.println(p.Theme.PlainHelp())
		return false
	}
	name, args, ok := parseSlash(text)
	if !ok {
		p.println("Unknown command " + text + ". Try /help.")
		return false
	}
	switch name {
	case "help":
		p.println(p.Theme.PlainHelp())
	case "exit", "quit":
		return true
	case "new":
		if !p.hasBackend() {
			return false
		}
		chat := p.Backend.NewChat()
		p.printf("Started a new chat (%s).\n", chatLabel(chat))
	case "chats":
		p.showChats()
	case "open":
		if len(args) == 0 {
			p.fail(errors.New(usageOpen))
			return false
		}
		p.openChat(args[0])
	case "rename":
		if !p.hasBackend() {
			return false
		}
		if len(args) == 0 {
			p.fail(errors.New(UsageRename))
			return false
		}
		return p.runOutcome(p.Backend.Command("rename", args))
	case "pin", "unpin", "archive", "unarchive":
		if !p.hasBackend() {
			return false
		}
		return p.runOutcome(p.Backend.Command(name, args))
	case "delete":
		if !p.hasBackend() {
			return false
		}
		if !p.StdinIsTTY {
			p.fail(errors.New("/delete is disabled when stdin is not a terminal"))
			return false
		}
		if len(args) != 1 || args[0] != "--yes" {
			p.fail(errors.New(UsageDelete))
			return false
		}
		return p.runOutcome(p.Backend.Command("delete", []string{"--yes"}))
	case "search":
		if !p.hasBackend() {
			return false
		}
		if len(args) == 0 {
			p.fail(errors.New(UsageSearch))
			return false
		}
		return p.runOutcome(p.Backend.Command("search", args))
	case "history":
		p.showHistory()
	case "find":
		if len(args) == 0 {
			p.fail(errors.New(usageFind))
			return false
		}
		p.showFind(strings.Join(args, " "))
	case "retry", "regen":
		p.println(retryPlainNote)
	case "copy":
		p.copyCode(args)
	case "export":
		p.showExport()
	case "status":
		if !p.hasBackend() {
			return false
		}
		return p.runOutcome(p.Backend.Command("status", nil))
	case "accounts":
		if !p.hasBackend() {
			return false
		}
		return p.runOutcome(p.Backend.Command("account", []string{"list"}))
	case "account":
		if !p.hasBackend() {
			return false
		}
		if len(args) == 0 {
			args = []string{"list"}
		}
		guarded, blocked := p.guardAccount(args)
		if blocked {
			return false
		}
		return p.runOutcome(p.Backend.Command("account", guarded))
	default:
		p.println(unknownCommand(name))
	}
	return false
}

// guardAccount refuses destructive account commands in the line-mode REPL
// unless stdin is a terminal, and requires an explicit --yes for removal.
// The full-screen UI keeps its own confirmation flow.
func (p *PlainREPL) guardAccount(args []string) ([]string, bool) {
	if len(args) == 0 {
		return args, false
	}
	switch args[0] {
	case "add":
		if !p.StdinIsTTY {
			p.fail(errors.New("/account add requires an interactive terminal"))
			return nil, true
		}
	case "remove", "delete":
		if !p.StdinIsTTY {
			p.fail(errors.New("/account remove is disabled when stdin is not a terminal"))
			return nil, true
		}
		confirmed := false
		cleaned := make([]string, 0, len(args))
		for _, arg := range args {
			if arg == "--yes" {
				confirmed = true
				continue
			}
			cleaned = append(cleaned, arg)
		}
		if !confirmed || len(cleaned) < 2 {
			p.println("Removing an account deletes its saved credentials. Run /account remove <n> --yes to confirm.")
			return nil, true
		}
		return cleaned, false
	}
	return args, false
}

func (p *PlainREPL) hasBackend() bool {
	if p.Backend == nil {
		p.fail(errors.New("no backend configured"))
		return false
	}
	return true
}

func chatLabel(chat ChatInfo) string {
	return cmp.Or(chat.Title, chat.ID, "new chat")
}

func (p *PlainREPL) showChats() {
	if !p.hasBackend() {
		return
	}
	chats, err := p.Backend.Chats()
	if err != nil {
		p.fail(err)
		return
	}
	current := p.Backend.Current()
	for i, chat := range chats {
		mark := " "
		if chat.ID == current.ID {
			mark = "*"
		}
		p.printf("%s %d. %s\n", mark, i+1, textutil.SingleLine(cmp.Or(chat.Title, "Untitled")))
	}
}

func (p *PlainREPL) openChat(target string) {
	if !p.hasBackend() {
		return
	}
	chat, err := p.Backend.Open(target)
	if err != nil {
		p.fail(err)
		return
	}
	p.printf("Opened %s.\n", textutil.SingleLine(chatLabel(chat)))
}

func (p *PlainREPL) showHistory() {
	if !p.hasBackend() {
		return
	}
	msgs, err := p.Backend.History()
	if err != nil {
		p.fail(err)
		return
	}
	if len(msgs) == 0 {
		p.println("No messages in this chat yet.")
		return
	}
	for _, msg := range msgs {
		switch msg.Role {
		case RoleUser:
			p.printf("You: %s\n", textutil.Safe(msg.Text))
		case RoleMuse:
			p.printf("Muse: %s\n", textutil.Safe(msg.Text))
		}
	}
}

func (p *PlainREPL) showFind(query string) {
	if !p.hasBackend() {
		return
	}
	msgs, err := p.Backend.History()
	if err != nil {
		p.fail(err)
		return
	}
	p.println(findMessage(msgs, query))
}

func (p *PlainREPL) copyCode(args []string) {
	if !p.hasBackend() {
		return
	}
	msgs, err := p.Backend.History()
	if err != nil {
		p.fail(err)
		return
	}
	text, note, isErr := resolveCopy(msgs, args)
	if text == "" {
		if isErr {
			p.fail(errors.New(note))
		} else {
			p.println(note)
		}
		return
	}
	if !p.canWriteOSC52() {
		if systemCopy(text) != nil {
			p.fail(fmt.Errorf("%s", osc52UnavailableNote))
			return
		}
		p.println(note)
		return
	}
	if _, err := io.WriteString(p.outW(), osc52(text)); err != nil && systemCopy(text) != nil {
		p.fail(fmt.Errorf("%s", osc52UnavailableNote))
		return
	}
	p.println(note)
}

func (p *PlainREPL) showExport() {
	if !p.hasBackend() {
		return
	}
	out := exportOutcome(p.Backend)
	if out.Err != nil {
		p.fail(out.Err)
		return
	}
	for _, line := range out.Lines {
		p.println(line)
	}
}

// runOutcome prints an Outcome and handles its exec/quit request.
func (p *PlainREPL) runOutcome(out Outcome) bool {
	if out.Err != nil {
		p.fail(out.Err)
	}
	for _, line := range out.Lines {
		p.println(line)
	}
	if out.Exec != nil {
		if out.Exec.Stdin == nil {
			out.Exec.Stdin = os.Stdin
		}
		if out.Exec.Stdout == nil {
			out.Exec.Stdout = p.outW()
		}
		if out.Exec.Stderr == nil {
			out.Exec.Stderr = p.errW()
		}
		if err := out.Exec.Run(); err != nil {
			p.fail(err)
			return false
		}
		p.stateChanged = true
	}
	if out.StateChanged {
		p.stateChanged = true
	}
	if out.Message != "" {
		p.println(out.Message)
	}
	return out.Quit || out.Exec != nil
}

// canWriteOSC52 reports whether copying through OSC 52 can work on Out.
func (p *PlainREPL) canWriteOSC52() bool {
	if IsDumbTerminal() {
		return false
	}
	if p.OutIsTTY {
		return true
	}
	return writerIsTerminal(p.outW())
}
