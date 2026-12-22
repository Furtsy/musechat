package cli

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// maxStdinPromptBytes caps piped input so a stray `cat bigfile |` cannot send
// an unbounded prompt.
const maxStdinPromptBytes = 1 << 20

const (
	maxAttachmentBytes = 1 << 20
	maxAttachments     = 10
	maxAttachTotal     = 2 << 20
)

// readStdinPrompt returns the prompt for a piped `musechat chat|ask`: the stdin
// text, a blank line, then the prompt arguments. Empty stdin yields only the
// arguments.
func readStdinPrompt(in io.Reader, args []string) (string, error) {
	data, err := io.ReadAll(io.LimitReader(in, maxStdinPromptBytes+1))
	if err != nil {
		return "", fmt.Errorf("cannot read stdin: %w", err)
	}
	if len(data) > maxStdinPromptBytes {
		return "", usagef("stdin is larger than %d KiB; pipe a smaller excerpt", maxStdinPromptBytes>>10)
	}
	parts := make([]string, 0, 2)
	for _, part := range []string{string(data), strings.Join(args, " ")} {
		if part = strings.TrimSpace(part); part != "" {
			parts = append(parts, part)
		}
	}
	return strings.Join(parts, "\n\n"), nil
}

// chatPrompt builds the prompt of `musechat chat|ask`. Stdin is read only when
// it is the sole source (no prompt arguments), or when asked for with `-` as
// the prompt or --stdin. With arguments present it is never touched, so
// `while read q; do musechat chat "$q"; done < file` and inherited pipes that
// never close cannot swallow the loop's input or hang.
//
// Files named with --file or an @path argument are read first and wrapped in
// <file> blocks, then the prompt follows.
func chatPrompt(f flags, rest []string, stdin io.Reader, stdinIsTTY bool) (string, error) {
	files, args, err := attachmentArgs(f, rest)
	if err != nil {
		return "", err
	}
	body, err := promptBody(f, args, stdin, stdinIsTTY)
	if err != nil {
		return "", err
	}
	blocks, err := readAttachments(files)
	if err != nil {
		return "", err
	}
	if len(blocks) > 0 && body == "" {
		return "", usagef("--file and @path need a prompt too: musechat ask --file notes.md \"summarize this\"")
	}
	if len(blocks) == 0 {
		return body, nil
	}
	if body != "" {
		blocks = append(blocks, body)
	}
	return strings.Join(blocks, "\n\n"), nil
}

// promptBody applies the stdin rules without looking at attachments.
func promptBody(f flags, rest []string, stdin io.Reader, stdinIsTTY bool) (string, error) {
	var args []string
	explicit := f.has("stdin")
	for _, arg := range rest {
		if arg == "-" {
			explicit = true
			continue
		}
		args = append(args, arg)
	}
	if len(args) > 0 && !explicit {
		return strings.TrimSpace(strings.Join(args, " ")), nil
	}
	if stdinIsTTY {
		if explicit {
			return "", usagef("--stdin (or a `-` prompt) needs piped input, but stdin is a terminal")
		}
		return "", nil
	}
	return readStdinPrompt(stdin, args)
}

// attachmentArgs separates file paths from prompt arguments. A token starting
// with "@" names a file; "\@token" sends a literal leading @.
func attachmentArgs(f flags, rest []string) (files, args []string, err error) {
	for _, path := range f.allValues("file") {
		path = strings.TrimSpace(path)
		if path == "" {
			return nil, nil, usagef("--file needs a path")
		}
		files = append(files, path)
	}
	for _, arg := range rest {
		switch {
		case strings.HasPrefix(arg, `\@`):
			args = append(args, arg[1:])
		case strings.HasPrefix(arg, "@") && len(arg) > 1:
			files = append(files, arg[1:])
		default:
			args = append(args, arg)
		}
	}
	if len(files) > maxAttachments {
		return nil, nil, usagef("at most %d files can be attached", maxAttachments)
	}
	return files, args, nil
}

// readAttachments reads each file and wraps it in a <file path="..."> block.
// Binary or non-UTF-8 input is refused rather than pasted into the prompt.
func readAttachments(paths []string) ([]string, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	blocks := make([]string, 0, len(paths))
	total := 0
	for _, path := range paths {
		data, err := readCapped(path, maxAttachmentBytes)
		if err != nil {
			return nil, usagef("cannot read attachment %q: %v", path, err)
		}
		if len(data) > maxAttachmentBytes {
			return nil, usagef("attachment %q is larger than %d KiB", path, maxAttachmentBytes>>10)
		}
		total += len(data)
		if total > maxAttachTotal {
			return nil, usagef("attachments total more than %d KiB", maxAttachTotal>>10)
		}
		if bytes.IndexByte(data, 0) >= 0 {
			return nil, usagef("attachment %q looks binary; attach a text file", path)
		}
		if !utf8.Valid(data) {
			return nil, usagef("attachment %q is not valid UTF-8; attach a UTF-8 text file", path)
		}
		text := strings.TrimRight(string(data), "\r\n")
		blocks = append(blocks, fmt.Sprintf("<file path=%q>\n%s\n</file>", filepath.ToSlash(path), text))
	}
	return blocks, nil
}

// readCapped reads at most limit+1 bytes of path, so an oversized file is
// detected without loading it and an endless source such as /dev/zero or a
// FIFO that never closes with data still stops. Directories are refused.
func readCapped(path string, limit int) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	if info, err := file.Stat(); err == nil && info.IsDir() {
		return nil, fmt.Errorf("is a directory")
	}
	return io.ReadAll(io.LimitReader(file, int64(limit)+1))
}
