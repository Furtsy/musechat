package cli

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/Furtsy/musechat/internal/chat"
	"github.com/Furtsy/musechat/internal/hatch"
	"github.com/Furtsy/musechat/internal/state"
	"github.com/Furtsy/musechat/internal/textutil"
)

const (
	fixOutputLines = 40
	fixTailBytes   = 256 * 1024
	fixOutputCap   = 8 * 1024
)

// fixInput is everything the fix prompt is built from.
type fixInput struct {
	cmd     string
	exit    string // empty when unknown
	output  string
	osName  string
	shell   string
	cwdBase string
}

func fixCommand(st *state.State, f flags, log func(string, string)) error {
	input, err := fixInputFrom(f)
	if err != nil {
		return err
	}
	prompt := fixPrompt(input)
	return withConnection(st, f, log, func(_ *hatch.Client, service *chat.Service) error {
		reply, err := sideAsk(st, service)(prompt)
		if err != nil {
			return err
		}
		return printReply(os.Stdout, reply, f.has("json"))
	})
}

func fixInputFrom(f flags) (fixInput, error) {
	input := fixInput{osName: runtime.GOOS, shell: shellName()}
	cmd, err := fixCommandText(f)
	if err != nil {
		return input, err
	}
	input.cmd = cmd
	if value := f.value("exit"); value != "" {
		code, err := strconv.Atoi(value)
		if err != nil {
			return input, usagef("--exit must be an integer")
		}
		input.exit = strconv.Itoa(code)
	}
	if cwd, err := os.Getwd(); err == nil {
		input.cwdBase = filepath.Base(cwd)
	}
	if path := f.value("output-file"); path != "" {
		output, err := tailFile(path, fixOutputLines)
		if err != nil {
			return input, fmt.Errorf("cannot read --output-file: %w", err)
		}
		input.output = output
	}
	return input, nil
}

// fixCommandUsage is the usage error for a missing command text.
const fixCommandUsage = "usage: musechat fix --cmd <command> | --cmd-env VAR [--exit N] [--output-file F]"

// fixEnvVar is the variable the shell snippets pass the command in; keeping the
// text off argv avoids quoting and argument-injection problems.
const fixEnvVar = "MUSE_FIX_CMD"

// fixCommandText returns the failed command from --cmd, from the variable named
// by --cmd-env, or from MUSE_FIX_CMD when neither flag is given.
func fixCommandText(f flags) (string, error) {
	cmd, name := f.value("cmd"), f.value("cmd-env")
	switch {
	case cmd != "" && name != "":
		return "", usagef("use either --cmd or --cmd-env, not both")
	case cmd == "":
		cmd = os.Getenv(cmp.Or(name, fixEnvVar))
	}
	if cmd = strings.TrimSpace(cmd); cmd == "" {
		return "", usagef("%s", fixCommandUsage)
	}
	return cmd, nil
}

func shellName() string {
	if shell := os.Getenv("SHELL"); shell != "" {
		return filepath.Base(shell)
	}
	if runtime.GOOS == "windows" && os.Getenv("PSModulePath") == "" {
		return "cmd"
	}
	if runtime.GOOS == "windows" {
		return "powershell"
	}
	return "sh"
}

// fixPrompt asks Muse to explain a failure. Secrets are redacted because the
// command and its output leave the machine.
func fixPrompt(in fixInput) string {
	var b strings.Builder
	b.WriteString("A shell command failed. Explain briefly why, then propose one corrected command in a code block.\n")
	fmt.Fprintf(&b, "OS: %s\nShell: %s\nWorking directory: %s\n", in.osName, in.shell, cmp.Or(in.cwdBase, "(unknown)"))
	fmt.Fprintf(&b, "Command: %s\n", textutil.Redact(in.cmd))
	if in.exit != "" {
		fmt.Fprintf(&b, "Exit code: %s\n", in.exit)
	}
	if in.output != "" {
		fmt.Fprintf(&b, "Last output lines:\n```\n%s\n```\n", textutil.Redact(in.output))
	}
	return b.String()
}

// tailFile returns the last n lines of the file at path, capped in size.
func tailFile(path string, n int) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return "", err
	}
	offset := max(0, info.Size()-fixTailBytes)
	data := make([]byte, info.Size()-offset)
	if _, err := file.ReadAt(data, offset); err != nil && err != io.EOF {
		return "", err
	}
	if offset > 0 {
		if cut := bytes.IndexByte(data, '\n'); cut >= 0 {
			data = data[cut+1:] // the first line is probably partial
		}
	}
	// Redact the whole window first: a secret (or a key block that lost its
	// BEGIN line) must not survive just because the cut splits it.
	window := textutil.Redact(textutil.Safe(string(data)))
	lines := strings.Split(strings.TrimRight(window, "\n"), "\n")
	text := strings.Join(lines[max(0, len(lines)-n):], "\n")
	if len(text) > fixOutputCap {
		text = text[len(text)-fixOutputCap:]
	}
	return strings.ToValidUTF8(text, ""), nil
}

func printReply(out io.Writer, reply string, asJSON bool) error {
	reply = strings.TrimSpace(textutil.Safe(reply))
	if asJSON {
		data, err := json.MarshalIndent(map[string]string{"reply": reply}, "", "  ")
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, "%s\n", data)
		return err
	}
	_, err := fmt.Fprintln(out, reply)
	return err
}
