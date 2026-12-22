package agent

import (
	"bufio"
	"fmt"
	"io"
	"regexp"
	"runtime"
	"strings"

	"github.com/Furtsy/musechat/internal/textutil"
)

// Decision is the user's answer to an approval question.
type Decision string

// Approval outcomes.
const (
	Yes  Decision = "yes"
	No   Decision = "no"
	Quit Decision = "quit"
)

// maxPromptTries bounds how often an unrecognised answer is asked again.
const maxPromptTries = 3

type lineResult struct {
	line string
	err  error
}

// Approver decides whether writes, commands and secret reads may proceed.
// Nothing but an explicit flag or an interactive "yes" approves anything.
type Approver struct {
	In *bufio.Reader
	// Done aborts a pending question (Ctrl+C); nil never aborts.
	Done        <-chan struct{}
	Out         io.Writer
	Interactive bool
	AutoEdits   bool
	AllowSafe   bool
	// Allow and Deny list exact commands or prefixes ending in "*". Deny wins
	// over every other approval, including AllowSafe.
	Allow []string
	Deny  []string

	// allEdits is set per Run, only after a change approved with "all" applied.
	allEdits   bool
	pendingAll bool

	// vet has the last word before a command runs unasked, set per Run; safeList
	// tells it which list matched. nil checks the command text only.
	vet func(command string, safeList bool) bool

	// One long-lived goroutine reads In so a cancelled prompt leaks nothing; a
	// read still in flight when a prompt is cancelled is reused by the next one.
	reqs    chan *bufio.Reader
	lines   chan lineResult
	pending bool
}

// reset clears the state that must not outlive one Run.
func (a *Approver) reset() { a.allEdits, a.pendingAll = false, false }

// Applied tells the approver that the last approved change was written, which
// is when an "all edits" answer starts to count.
func (a *Approver) Applied() {
	if a.pendingAll {
		a.allEdits, a.pendingAll = true, false
	}
}

// close stops the reader goroutine; a read already in flight finishes alone.
func (a *Approver) close() {
	if a.reqs != nil {
		close(a.reqs)
		a.reqs = nil
	}
}

func (a *Approver) readLine() (line string, ok bool, err error) {
	if a.reqs == nil {
		a.reqs, a.lines = make(chan *bufio.Reader), make(chan lineResult, 1)
		go func(reqs <-chan *bufio.Reader, lines chan<- lineResult) {
			for in := range reqs {
				line, err := in.ReadString('\n')
				lines <- lineResult{line, err}
			}
		}(a.reqs, a.lines)
	}
	if !a.pending {
		a.reqs <- a.In
		a.pending = true
	}
	select {
	case r := <-a.lines:
		a.pending = false
		return r.line, true, r.err
	case <-a.Done:
		return "", false, nil
	}
}

func (a *Approver) cancelled() bool {
	select {
	case <-a.Done:
		return true
	default:
		return false
	}
}

// ask returns "y", "n", "a" or "q". Only the whole words y/yes, n/no, a/all and
// q/quit count (a/all only when allowAll); an empty line means no, anything
// else is asked again and becomes no after maxPromptTries.
func (a *Approver) ask(question string, allowAll bool) string {
	for try := 0; try < maxPromptTries; try++ {
		if a.cancelled() {
			return "q"
		}
		_, _ = fmt.Fprint(a.Out, question)
		line, ok, err := a.readLine()
		if !ok {
			return "q"
		}
		word := strings.ToLower(strings.TrimSpace(line))
		if err != nil && word == "" {
			return "q"
		}
		switch word {
		case "y", "yes":
			return "y"
		case "n", "no", "":
			return "n"
		case "q", "quit":
			return "q"
		case "a", "all":
			if allowAll {
				return "a"
			}
		}
		if err != nil {
			return "q"
		}
		_, _ = fmt.Fprintln(a.Out, "Please answer yes, no or quit.")
	}
	return "n"
}

// Edit asks whether to apply a diff for rel. The diff must already be on screen.
func (a *Approver) Edit(rel string) (Decision, string) {
	a.pendingAll = false
	switch {
	case a.AutoEdits || a.allEdits:
		return Yes, "auto-edits"
	case !a.Interactive:
		return No, "not interactive; pass --auto-edits to allow writes"
	}
	switch a.ask(fmt.Sprintf("Apply this change to %s? [y]es / [n]o / [a]ll edits this session / [q]uit (default n): ", textutil.Safe(rel)), true) {
	case "y":
		return Yes, "user"
	case "a":
		a.pendingAll = true
		return Yes, "user: all edits this session"
	case "q":
		return Quit, "user"
	}
	return No, "user"
}

// EditSecret asks about one change to a credentials-like file. It always needs
// an explicit answer for this very change, even with --auto-edits or "all".
func (a *Approver) EditSecret(rel string) (Decision, string) {
	a.pendingAll = false
	if !a.Interactive {
		return No, "not interactive; changes to secrets files always need a per-change answer"
	}
	switch a.ask(fmt.Sprintf("Apply this change to secrets file %s? [y]es / [n]o / [q]uit (default n): ", textutil.Safe(rel)), false) {
	case "y":
		return Yes, "user"
	case "q":
		return Quit, "user"
	}
	return No, "user"
}

// Command asks whether to run a shell command.
func (a *Approver) Command(command string) (Decision, string) {
	if strings.ContainsAny(command, "\r\n\x00") {
		return No, "commands must be a single line without control characters"
	}
	if matchesCommand(a.Deny, command, false) {
		return No, "denied by config"
	}
	if a.AllowSafe && IsSafeCommand(command) && a.vetted(command, true) {
		return Yes, "safe-command allowlist"
	}
	if matchesCommand(a.Allow, command, true) && a.allowPatternOK(command) && a.vetted(command, false) {
		return Yes, "allowed by config"
	}
	if !a.Interactive {
		return No, "not interactive; only allowlisted commands run, with --allow-safe-commands"
	}
	warning := ""
	if longSpaceRe.MatchString(command) {
		warning = "Warning: this command contains a very long run of spaces. Read it to its end.\n"
	}
	switch a.ask(warning+fmt.Sprintf("Run `%s`? It starts in the project folder, but runs with YOUR full user permissions and can read or change files OUTSIDE this folder. [y]es / [n]o / [q]uit (default n): ", visible(command)), false) {
	case "y":
		return Yes, "user"
	case "q":
		return Quit, "user"
	}
	return No, "user"
}

func (a *Approver) vetted(command string, safeList bool) bool {
	return a.vet == nil || a.vet(command, safeList)
}

// allowPatternOK reports whether an allow pattern may auto-approve command. An
// exact pattern is the user's explicit choice, but a prefix pattern that
// covers a git command must also pass gitPrefixAllowed so the command takes
// the hardened direct git path with strict arguments.
func (a *Approver) allowPatternOK(command string) bool {
	if gitPrefixAllowed(command) {
		return true
	}
	trimmed := strings.TrimSpace(command)
	for _, pattern := range a.Allow {
		pattern = strings.TrimSpace(pattern)
		if pattern != "" && !strings.HasSuffix(pattern, "*") && trimmed == pattern {
			return true
		}
	}
	return false
}

// longSpaceRe finds padding that could push part of a command out of view.
var longSpaceRe = regexp.MustCompile(`[\s\p{Z}]{20,}`)

// Secret asks whether a credentials-like file may be sent to Muse.
func (a *Approver) Secret(rel string) Decision {
	if !a.Interactive {
		return No
	}
	switch a.ask(fmt.Sprintf("%s may contain secrets. Let Muse read or change it? [y]es / [n]o / [q]uit (default n): ", textutil.Safe(rel)), false) {
	case "y":
		return Yes
	case "q":
		return Quit
	}
	return No
}

// shellQuotes removes the characters sh and cmd.exe use to quote or escape.
var shellQuotes = strings.NewReplacer(`"`, "", "'", "", `\`, "", "^", "")

// unsafeForPrefix reports whether command could chain, redirect, substitute or
// write a file when a shell runs it, so a prefix allow pattern must not cover it.
// Shells drop quotes and escapes, so --output is looked for without them, and
// braces (and % in cmd.exe) can assemble it from pieces.
func unsafeForPrefix(command, goos string) bool {
	if strings.ContainsAny(command, ";&|`$()<>{}\n\r") || goos == "windows" && strings.Contains(command, "%") {
		return true
	}
	if strings.Contains(shellQuotes.Replace(command), "--output") {
		return true
	}
	for _, r := range command {
		if r < 0x20 && r != '\t' || r == 0x7f {
			return true
		}
	}
	return false
}

// endsAtWord reports whether prefix covers whole words of command, so that
// "git diff*" covers "git diff --stat" but not "git difftool", which runs any
// program it is given. A quote or escape right after the prefix does not end the
// word: a shell reads git diff""tool as git difftool. command must start with
// prefix.
func endsAtWord(prefix, command string) bool {
	rest := command[len(prefix):]
	return prefix == "" || rest == "" || !isWordByte(prefix[len(prefix)-1]) || !isWordByte(rest[0]) && !strings.ContainsRune("\"'\\^", rune(rest[0]))
}

func isWordByte(b byte) bool {
	return b == '_' || b == '-' || b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= 0x80
}

// matchesCommand reports whether command matches an exact pattern or a prefix
// ending in "*". Patterns are case-sensitive, like shell commands. With
// allow set, a prefix pattern must end at a word boundary and never matches a
// command with shell metacharacters, control characters or "--output"; exact
// patterns still do.
// Deny matching (allow false) stays as broad as written.
func matchesCommand(patterns []string, command string, allow bool) bool {
	command = strings.TrimSpace(command)
	for _, pattern := range patterns {
		pattern = strings.TrimSpace(pattern)
		if pattern == "" {
			continue
		}
		if prefix, ok := strings.CutSuffix(pattern, "*"); ok {
			if strings.HasPrefix(command, prefix) && (!allow || endsAtWord(prefix, command) && !unsafeForPrefix(command, runtime.GOOS)) {
				return true
			}
			continue
		}
		if command == pattern {
			return true
		}
	}
	return false
}
