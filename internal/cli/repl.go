package cli

import (
	"bufio"
	"fmt"
	"os"
	"strings"

	"github.com/Furtsy/musechat/internal/chat"
	"github.com/Furtsy/musechat/internal/state"
	"github.com/Furtsy/musechat/internal/textutil"
	"github.com/Furtsy/musechat/internal/tui"
)

const maxReplLineBytes = 4 * 1024 * 1024

func repl(st *state.State, f flags, service *chat.Service, p painter) error {
	// A dumb terminal cannot redraw a full-screen UI: use the line REPL.
	if isTTY(os.Stdin) && isTTY(os.Stdout) && !tui.IsDumbTerminal() {
		return runInteractiveREPL(st, f, service)
	}
	return runPlainREPLWith(st, service, p, f.cfg.TUIHistoryEnabled())
}

// runPlainREPLWith reads prompts line by line when stdin or stdout is not a terminal.
func runPlainREPLWith(st *state.State, service *chat.Service, p painter, historyEnabled bool) error {
	theme := tui.New(false, false)
	lineREPL := tui.NewPlainREPL(&serviceBackend{st: st, service: service}, theme, os.Stdout, os.Stderr)
	lineREPL.StdinIsTTY = isTTY(os.Stdin)
	lineREPL.NoHistory = !historyEnabled
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 1024), maxReplLineBytes)
	for scanner.Scan() {
		text := strings.TrimSpace(scanner.Text())
		switch {
		case text == "":
		case text == "?" || strings.HasPrefix(text, "/"):
			if lineREPL.HandleSlash(text) {
				return plainREPLExit(lineREPL)
			}
		default:
			lineREPL.RecordInput(text)
			plainSend(text, st, service, p, theme)
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	return plainREPLExit(lineREPL)
}

// plainREPLExit mirrors runInteractiveREPL: account commands change state on
// disk themselves, and ordinary messages save state in plainSend, so
// withConnection must not overwrite the file with its pre-REPL snapshot.
func plainREPLExit(lineREPL *tui.PlainREPL) error {
	if lineREPL != nil && lineREPL.StateChanged() {
		return errStateChanged
	}
	return errSkipSave
}

func plainSend(text string, st *state.State, service *chat.Service, p painter, theme *tui.Theme) {
	_, _ = fmt.Fprintln(os.Stdout, theme.Dim("  thinking..."))
	reply, _, _, err := service.Send(text, st.CurrentSession, false)
	if err != nil {
		printReplError(p, err)
		return
	}
	_ = state.Save(st)
	_, _ = fmt.Fprintf(os.Stdout, "\n  %s\n\n", strings.TrimSpace(textutil.Safe(reply)))
}

func printReplError(p painter, err error) {
	_, _ = fmt.Fprintf(os.Stderr, "%s: %s\n\n", p.paint("red", "error"), textutil.Safe(err.Error()))
}
