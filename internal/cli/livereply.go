package cli

import (
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/Furtsy/musechat/internal/textutil"
	"github.com/charmbracelet/x/ansi"
)

// spinnerFrames is the wait indicator shown on stderr until Muse's first words.
var spinnerFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// liveReply prints a one-shot reply on a terminal as it grows. Muse's reply is
// polled, so each partial is the whole text so far: liveReply prints only the
// part past what is already on screen. Until the first text arrives, a spinner
// on stderr shows that the request is alive.
//
// A partial that does not extend the printed text means Muse rewrote its
// answer; nothing more is streamed and finish prints the final reply in full
// on a fresh line, so the screen never shows a silently spliced answer.
type liveReply struct {
	out, errOut io.Writer
	prefix      string // "muse: ", already painted
	spin        bool
	// render, when set, formats a finished Markdown reply; size reports the
	// terminal's columns and rows. finish then replaces the raw streamed text
	// with the rendered one, if it can tell exactly how many rows to erase.
	render func(text string, width int) string
	size   func() (width, height int)

	mu       sync.Mutex
	started  bool   // the prefix is on screen
	printed  string // sanitized text already written to out
	diverged bool
	spinning bool
	stop     chan struct{}
	done     chan struct{}
}

func newLiveReply(out, errOut io.Writer, prefix string, spin bool) *liveReply {
	return &liveReply{out: out, errOut: errOut, prefix: prefix, spin: spin}
}

// startSpinner draws the wait indicator until the first text or finish.
func (l *liveReply) startSpinner() {
	if !l.spin {
		return
	}
	l.mu.Lock()
	l.spinning = true
	l.stop, l.done = make(chan struct{}), make(chan struct{})
	l.mu.Unlock()
	go func() {
		defer close(l.done)
		ticker := time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()
		started := time.Now()
		for frame := 0; ; frame++ {
			l.mu.Lock()
			_, _ = fmt.Fprintf(l.errOut, "\r%s waiting for Muse… %ds", spinnerFrames[frame%len(spinnerFrames)], int(time.Since(started).Seconds()))
			l.mu.Unlock()
			select {
			case <-l.stop:
				return
			case <-ticker.C:
			}
		}
	}()
}

// stopSpinner erases the indicator. Callers hold no lock.
func (l *liveReply) stopSpinner() {
	l.mu.Lock()
	if !l.spinning {
		l.mu.Unlock()
		return
	}
	l.spinning = false
	close(l.stop)
	l.mu.Unlock()
	<-l.done
	l.mu.Lock()
	_, _ = fmt.Fprint(l.errOut, "\r\x1b[K")
	l.mu.Unlock()
}

// partial receives the full reply text seen so far.
func (l *liveReply) partial(text string) {
	text = strings.TrimSpace(textutil.Safe(text))
	if text == "" {
		return
	}
	l.stopSpinner()
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.diverged {
		return
	}
	tail, ok := strings.CutPrefix(text, l.printed)
	if !ok {
		l.diverged = true
		return
	}
	if !l.started {
		l.started = true
		_, _ = io.WriteString(l.out, l.prefix)
	}
	// Tabs are expanded so the rows on screen can be counted later.
	_, _ = io.WriteString(l.out, strings.ReplaceAll(tail, "\t", "    "))
	l.printed = text
}

// finish prints whatever of the final reply is not on screen yet and ends the
// line. reply is the raw final text.
func (l *liveReply) finish(reply string) {
	l.stopSpinner()
	reply = strings.TrimSpace(textutil.Safe(reply))
	l.mu.Lock()
	defer l.mu.Unlock()
	tail, ok := strings.CutPrefix(reply, l.printed)
	rendered, width, height := l.rendered(reply)
	switch {
	case !l.started && rendered != "":
		_, _ = io.WriteString(l.out, l.prefix+"\n"+rendered+"\n")
	case !l.started:
		_, _ = io.WriteString(l.out, l.prefix+reply+"\n")
	case ok && !l.diverged && rendered != "":
		_, _ = io.WriteString(l.out, strings.ReplaceAll(tail, "\t", "    "))
		rows := screenRows(ansi.Strip(l.prefix)+strings.ReplaceAll(reply, "\t", "    "), width)
		if rows >= height {
			// The start of the raw text has scrolled away and cannot be
			// erased; leave it rather than half-replace it.
			_, _ = io.WriteString(l.out, "\n")
			return
		}
		// Back to the first row of the reply, clear to the end of the
		// screen, and print the rendered version in its place.
		erase := "\r\x1b[J"
		if rows > 1 {
			erase = fmt.Sprintf("\r\x1b[%dA\x1b[J", rows-1)
		}
		_, _ = io.WriteString(l.out, erase+l.prefix+"\n"+rendered+"\n")
	case ok && !l.diverged:
		_, _ = io.WriteString(l.out, tail+"\n")
	default:
		_, _ = io.WriteString(l.out, "\n\n(Muse revised its answer while writing it; the final version follows.)\n"+l.prefix+reply+"\n")
	}
}

// rendered returns the formatted reply and the terminal size, or "" when the
// reply is plain prose (printed as it came) or rendering is off.
func (l *liveReply) rendered(reply string) (string, int, int) {
	if l.render == nil || l.size == nil || !looksLikeMarkdown(reply) {
		return "", 0, 0
	}
	width, height := l.size()
	if width < 20 || height < 2 {
		return "", 0, 0
	}
	return l.render(reply, min(width, maxRenderWidth)), width, height
}

// maxRenderWidth keeps rendered replies readable on very wide terminals.
const maxRenderWidth = 100

// looksLikeMarkdown reports whether rendering would change how text reads:
// a fence, heading, list, quote, emphasis or inline code.
func looksLikeMarkdown(text string) bool {
	if strings.Contains(text, "```") || strings.Contains(text, "**") || strings.Count(text, "`") >= 2 {
		return true
	}
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(trimmed, "# "), strings.HasPrefix(trimmed, "## "), strings.HasPrefix(trimmed, "### "),
			strings.HasPrefix(trimmed, "- "), strings.HasPrefix(trimmed, "* "), strings.HasPrefix(trimmed, "> "):
			return true
		}
		if dot := strings.Index(trimmed, ". "); dot > 0 && dot <= 3 && strings.Trim(trimmed[:dot], "0123456789") == "" {
			return true
		}
	}
	return false
}

// screenRows counts the terminal rows text takes at width columns, with the
// terminal's deferred wrap: a line exactly width columns wide takes one row.
func screenRows(text string, width int) int {
	rows := 0
	for _, line := range strings.Split(text, "\n") {
		rows += max(1, (ansi.StringWidth(line)+width-1)/width)
	}
	return rows
}

// abort ends the line after a failure so the error starts on its own line.
func (l *liveReply) abort() {
	l.stopSpinner()
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.started {
		_, _ = io.WriteString(l.out, "\n")
	}
}
