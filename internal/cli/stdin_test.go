package cli

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// failingReader fails the test when anything reads from it.
type failingReader struct{ t *testing.T }

func (r failingReader) Read([]byte) (int, error) {
	r.t.Helper()
	r.t.Error("stdin was read")
	return 0, io.EOF
}

func parseFlags(t *testing.T, argv ...string) flags {
	t.Helper()
	f, err := parseArgs(argv)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestChatPromptWithArgumentsNeverTouchesStdin(t *testing.T) {
	f := parseFlags(t, "chat", "hello", "there")
	got, err := chatPrompt(f, f.args[1:], failingReader{t}, false)
	if err != nil || got != "hello there" {
		t.Fatalf("prompt = %q, err = %v", got, err)
	}
	got, err = chatPrompt(f, f.args[1:], failingReader{t}, true)
	if err != nil || got != "hello there" {
		t.Fatalf("prompt on a terminal = %q, err = %v", got, err)
	}
}

func TestChatPromptStdinFlagCombinesPipeAndArguments(t *testing.T) {
	f := parseFlags(t, "ask", "--stdin", "commit message")
	got, err := chatPrompt(f, f.args[1:], strings.NewReader("diff body\n"), false)
	if err != nil || got != "diff body\n\ncommit message" {
		t.Fatalf("prompt = %q, err = %v", got, err)
	}
}

func TestChatPromptDashReadsStdin(t *testing.T) {
	f := parseFlags(t, "chat", "-")
	got, err := chatPrompt(f, f.args[1:], strings.NewReader("from pipe\n"), false)
	if err != nil || got != "from pipe" {
		t.Fatalf("prompt = %q, err = %v", got, err)
	}
	f = parseFlags(t, "chat", "summarize", "-")
	got, err = chatPrompt(f, f.args[1:], strings.NewReader("data"), false)
	if err != nil || got != "data\n\nsummarize" {
		t.Fatalf("prompt = %q, err = %v", got, err)
	}
}

func TestChatPromptWithoutArgumentsUsesPipedStdin(t *testing.T) {
	f := parseFlags(t, "chat")
	got, err := chatPrompt(f, f.args[1:], strings.NewReader("only stdin\n"), false)
	if err != nil || got != "only stdin" {
		t.Fatalf("prompt = %q, err = %v", got, err)
	}
	got, err = chatPrompt(f, f.args[1:], failingReader{t}, true)
	if err != nil || got != "" {
		t.Fatalf("terminal without arguments = %q, err = %v", got, err)
	}
}

func TestChatPromptStdinOnTerminalIsAUsageError(t *testing.T) {
	f := parseFlags(t, "chat", "--stdin", "x")
	if _, err := chatPrompt(f, f.args[1:], failingReader{t}, true); err == nil {
		t.Fatal("--stdin on a terminal succeeded")
	} else if code, _ := classify(err); code != exitUsage {
		t.Fatalf("exit code = %d", code)
	}
}

func TestChatPromptLoopReadsEachLineOnce(t *testing.T) {
	// `while read q; do musechat chat "$q"; done < file`: the loop's stdin
	// must still hold every line after each invocation.
	file := strings.NewReader("one\ntwo\n")
	for _, q := range []string{"one", "two"} {
		f := parseFlags(t, "chat", q)
		if got, err := chatPrompt(f, f.args[1:], file, false); err != nil || got != q {
			t.Fatalf("prompt = %q, err = %v", got, err)
		}
	}
	if file.Len() != len("one\ntwo\n") {
		t.Fatalf("stdin was consumed: %d bytes left", file.Len())
	}
}

func TestAttachFileFlagPrependsFileBlock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notes.md")
	if err := os.WriteFile(path, []byte("# Notes\nbody\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f := parseFlags(t, "ask", "--file", path, "summarize")
	got, err := chatPrompt(f, f.args[1:], failingReader{t}, true)
	if err != nil {
		t.Fatal(err)
	}
	want := `<file path="` + filepath.ToSlash(path) + `">` + "\n# Notes\nbody\n</file>\n\nsummarize"
	if got != want {
		t.Fatalf("prompt = %q, want %q", got, want)
	}
}

func TestAttachAtPathArgument(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.txt")
	if err := os.WriteFile(path, []byte("alpha"), 0o600); err != nil {
		t.Fatal(err)
	}
	f := parseFlags(t, "ask", "@"+path, "what", "changed?")
	got, err := chatPrompt(f, f.args[1:], failingReader{t}, true)
	if err != nil {
		t.Fatal(err)
	}
	want := `<file path="` + filepath.ToSlash(path) + `">` + "\nalpha\n</file>\n\nwhat changed?"
	if got != want {
		t.Fatalf("prompt = %q, want %q", got, want)
	}
}

func TestAttachAtPathCanBeEscaped(t *testing.T) {
	f := parseFlags(t, "ask", `\@home`, "is", "a", "literal")
	got, err := chatPrompt(f, f.args[1:], failingReader{t}, true)
	if err != nil || got != "@home is a literal" {
		t.Fatalf("prompt = %q, err = %v", got, err)
	}
}

func TestAttachFileErrors(t *testing.T) {
	dir := t.TempDir()
	binary := filepath.Join(dir, "bin")
	if err := os.WriteFile(binary, []byte{'a', 0, 'b'}, 0o600); err != nil {
		t.Fatal(err)
	}
	notUTF8 := filepath.Join(dir, "latin1.txt")
	if err := os.WriteFile(notUTF8, []byte{'c', 'a', 'f', 0xe9}, 0o600); err != nil {
		t.Fatal(err)
	}
	big := filepath.Join(dir, "big")
	if err := os.WriteFile(big, bytes.Repeat([]byte("x"), maxAttachmentBytes+1), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		argv []string
	}{
		{"missing prompt", []string{"ask", "--file", filepath.Join(dir, "none")}},
		{"missing file", []string{"ask", "--file", filepath.Join(dir, "none"), "x"}},
		{"binary", []string{"ask", "--file", binary, "x"}},
		{"invalid utf-8", []string{"ask", "--file", notUTF8, "x"}},
		{"too big", []string{"ask", "--file", big, "x"}},
		{"empty path", []string{"ask", "--file", "", "x"}},
		{"directory", []string{"ask", "--file", dir, "x"}},
		{"too many", []string{"ask", "@a", "@b", "@c", "@d", "@e", "@f", "@g", "@h", "@i", "@j", "@k", "x"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := parseFlags(t, tc.argv...)
			if _, err := chatPrompt(f, f.args[1:], failingReader{t}, true); err == nil {
				t.Fatal("expected an error")
			} else if code, _ := classify(err); code != exitUsage {
				t.Fatalf("exit code = %d, want usage", code)
			}
		})
	}
}

func TestAttachFileRejectsInvalidUTF8AndKeepsMultibyte(t *testing.T) {
	dir := t.TempDir()
	invalid := filepath.Join(dir, "invalid.txt")
	if err := os.WriteFile(invalid, []byte{'a', 0xff, 'b'}, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readAttachments([]string{invalid}); err == nil {
		t.Fatal("invalid UTF-8 attachment accepted")
	} else if !strings.Contains(err.Error(), "UTF-8") {
		t.Fatalf("error = %v, want UTF-8 message", err)
	} else if code, _ := classify(err); code != exitUsage {
		t.Fatalf("exit code = %d, want usage", code)
	}

	valid := filepath.Join(dir, "unicode.txt")
	body := "héllo — 東京 ✓\n"
	if err := os.WriteFile(valid, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	blocks, err := readAttachments([]string{valid})
	if err != nil {
		t.Fatal(err)
	}
	want := `<file path="` + filepath.ToSlash(valid) + `">` + "\nhéllo — 東京 ✓\n</file>"
	if len(blocks) != 1 || blocks[0] != want {
		t.Fatalf("blocks = %q, want %q", blocks, want)
	}
}

func TestAttachFileCombinesWithStdin(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(path, []byte("file body"), 0o600); err != nil {
		t.Fatal(err)
	}
	f := parseFlags(t, "ask", "--file", path, "--stdin", "question")
	got, err := chatPrompt(f, f.args[1:], strings.NewReader("piped"), false)
	if err != nil {
		t.Fatal(err)
	}
	want := `<file path="` + filepath.ToSlash(path) + `">` + "\nfile body\n</file>\n\npiped\n\nquestion"
	if got != want {
		t.Fatalf("prompt = %q, want %q", got, want)
	}
}

func TestHelpAndReadmeDocumentStdinFlag(t *testing.T) {
	help := helpText(makePainter(false))
	if !strings.Contains(help, "--stdin") || !strings.Contains(help, `musechat ask --stdin "commit message"`) {
		t.Error("help does not document --stdin with the piped example")
	}
	data, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Skip("README not found")
	}
	readme := string(data)
	if strings.Contains(readme, `git diff | musechat ask "commit message"`) {
		t.Error("README still shows the piped example without --stdin")
	}
	if !strings.Contains(readme, `git diff | musechat ask --stdin "commit message"`) {
		t.Error("README lacks the --stdin example")
	}
}

func TestIsTTYRejectsNonTerminals(t *testing.T) {
	null, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = null.Close() }()
	if isTTY(null) {
		t.Error("the null device counts as a terminal")
	}
	file, err := os.CreateTemp(t.TempDir(), "x")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	if isTTY(file) {
		t.Error("a regular file counts as a terminal")
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reader.Close() }()
	defer func() { _ = writer.Close() }()
	if isTTY(reader) || isTTY(writer) {
		t.Error("a pipe counts as a terminal")
	}
	if isTTY(nil) {
		t.Error("nil counts as a terminal")
	}
}

func TestAttachRepeatedFileFlagsKeepsEveryFile(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.md"), filepath.Join(dir, "b.md")
	for path, body := range map[string]string{a: "alpha", b: "beta"} {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	f := parseFlags(t, "ask", "--file", a, "--file="+b, "compare")
	got, err := chatPrompt(f, f.args[1:], failingReader{t}, true)
	if err != nil {
		t.Fatal(err)
	}
	want := `<file path="` + filepath.ToSlash(a) + `">` + "\nalpha\n</file>\n\n" +
		`<file path="` + filepath.ToSlash(b) + `">` + "\nbeta\n</file>\n\ncompare"
	if got != want {
		t.Fatalf("prompt = %q, want %q", got, want)
	}
}

func TestAttachEndlessSourceStops(t *testing.T) {
	if _, err := os.Stat("/dev/zero"); err != nil {
		t.Skip("no /dev/zero")
	}
	f := parseFlags(t, "ask", "--file", "/dev/zero", "x")
	if _, err := chatPrompt(f, f.args[1:], failingReader{t}, true); err == nil {
		t.Fatal("expected an error for an endless attachment")
	}
}
