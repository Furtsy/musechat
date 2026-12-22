package agent

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// Named caps keep every tool result and every file small and predictable.
const (
	MaxReadBytes       = 32 << 10
	maxListEntries     = 200
	maxSearchMatches   = 100
	maxSearchFileBytes = 1 << 20
	maxSearchFiles     = 20000
	maxSearchTotal     = 64 << 20
	maxListScan        = 10000
	maxSearchLineLen   = 200
	maxEditFileBytes   = 2 << 20
	maxWriteBytes      = 1 << 20
	binarySniffBytes   = 8000
)

// searchTimeout bounds one search; a variable so tests can shrink it.
var searchTimeout = 10 * time.Second

// searchEntryCap bounds the files and folders one search visits.
var searchEntryCap = maxSearchFiles

// searchTotalBudget bounds the bytes one search reads; a variable for tests.
var searchTotalBudget int64 = maxSearchTotal

// SecretError means the file looks like it holds credentials and needs an
// explicit per-file approval before its contents may be sent.
type SecretError struct{ Path string }

func (e *SecretError) Error() string {
	return fmt.Sprintf("%s looks like a secrets file and was not sent", e.Path)
}

// Tools executes the model's actions inside one sandbox.
type Tools struct {
	SB *Sandbox
	// BackupDir receives the original of every file before it is changed.
	BackupDir      string
	CommandTimeout time.Duration
	// Environ is the already scrubbed environment for commands.
	Environ []string
}

// isBinary treats NUL bytes and invalid UTF-8 (other than a rune cut at the
// end of the sample) as binary.
func isBinary(content []byte) bool {
	sample := content[:min(len(content), binarySniffBytes)]
	if bytes.IndexByte(sample, 0) >= 0 {
		return true
	}
	for len(sample) > 0 {
		r, size := utf8.DecodeRune(sample)
		if r == utf8.RuneError && size <= 1 {
			return len(sample) >= utf8.UTFMax || utf8.FullRune(sample)
		}
		sample = sample[size:]
	}
	return false
}

// ReadFile returns the redacted text of a file and its true size.
func (t *Tools) ReadFile(p string, allowSecret bool) (string, int64, error) {
	real, err := t.SB.Resolve(p)
	if err != nil {
		return "", 0, err
	}
	rel := t.SB.Rel(real)
	if !allowSecret && (IsSecretPath(p) || IsSecretPath(rel)) {
		return "", 0, &SecretError{Path: rel}
	}
	info, err := os.Stat(real)
	if err != nil {
		return "", 0, fmt.Errorf("cannot read %s: not found", rel)
	}
	if !info.Mode().IsRegular() {
		return "", 0, fmt.Errorf("%s is not a regular file", rel)
	}
	fileBytes, err := readCapped(real, MaxReadBytes+1)
	if err != nil {
		return "", 0, fmt.Errorf("cannot read %s: %w", rel, err)
	}
	if isBinary(fileBytes) {
		return "", info.Size(), fmt.Errorf("%s looks like a binary file (%d bytes) and was not sent", rel, info.Size())
	}
	text := string(fileBytes)
	if len(fileBytes) > MaxReadBytes {
		text = strings.ToValidUTF8(string(fileBytes[:MaxReadBytes]), "") + fmt.Sprintf("\n[truncated: file is %d bytes, showing the first %d]", info.Size(), MaxReadBytes)
	}
	return Redact(text), info.Size(), nil
}

func readCapped(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return io.ReadAll(io.LimitReader(f, limit))
}

// ListDir lists one directory, directories first marked with a trailing slash.
func (t *Tools) ListDir(p string) (string, int, error) {
	real, err := t.SB.Resolve(p)
	if err != nil {
		return "", 0, err
	}
	f, err := os.Open(real)
	if err != nil {
		return "", 0, fmt.Errorf("cannot list %s: %w", t.SB.Rel(real), err)
	}
	defer func() { _ = f.Close() }()
	var names []string
	scanned, more := 0, false
	for !more {
		batch, rerr := f.ReadDir(maxListEntries)
		for _, e := range batch {
			if scanned++; scanned > maxListScan {
				more = true
				break
			}
			if t.SB.isProtected(filepath.Join(real, e.Name())) {
				continue
			}
			names = append(names, entryLabel(e))
		}
		if rerr != nil {
			if rerr != io.EOF {
				return "", 0, fmt.Errorf("cannot list %s: %w", t.SB.Rel(real), rerr)
			}
			break
		}
	}
	sort.Strings(names)
	total := len(names)
	if total > maxListEntries {
		names = append(names[:maxListEntries], fmt.Sprintf("... %d more", total-maxListEntries))
	}
	if more {
		names = append(names, fmt.Sprintf("... listing stopped after %d entries", maxListScan))
	}
	return strings.Join(names, "\n"), total, nil
}

func entryLabel(e fs.DirEntry) string {
	switch {
	case e.IsDir():
		return e.Name() + "/"
	case e.Type()&fs.ModeSymlink != 0:
		return e.Name() + "@"
	}
	return e.Name()
}

// Search finds regexp matches in text files below p. The pattern is matched
// against redacted text, so match counts and positions cannot reveal a secret.
func (t *Tools) Search(ctx context.Context, pattern, p string) (string, int, error) {
	re, err := regexp.Compile(pattern)
	if err != nil {
		return "", 0, fmt.Errorf("invalid regular expression: %w", err)
	}
	base, err := t.SB.Resolve(p)
	if err != nil {
		return "", 0, err
	}
	if t.SB.InGit(base) {
		return "", 0, errors.New("search does not look inside .git")
	}
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, searchTimeout)
	defer cancel()
	run := &searchRun{tools: t, ctx: ctx, re: re}
	return run.finish(filepath.WalkDir(base, run.visit), parent)
}

// searchRun holds the running totals of one Search walk.
type searchRun struct {
	tools   *Tools
	ctx     context.Context
	re      *regexp.Regexp
	out     strings.Builder
	matches int
	entries int
	read    int64
	note    string
}

// visit is the filepath.WalkDirFunc of Search: it skips folders and files that
// must not be read and stops the walk when a cap is reached.
func (r *searchRun) visit(path string, d fs.DirEntry, werr error) error {
	if err := r.ctx.Err(); err != nil {
		return err
	}
	if werr != nil {
		return nil
	}
	if r.entries++; r.entries > searchEntryCap {
		r.note = fmt.Sprintf("[search stopped: more than %d files and folders]", searchEntryCap)
		return fs.SkipAll
	}
	if d.IsDir() {
		if r.tools.SB.InGit(path) || r.tools.SB.isProtected(path) {
			return filepath.SkipDir
		}
		return nil
	}
	rel := r.tools.SB.Rel(path)
	if !d.Type().IsRegular() || IsSecretPath(rel) {
		return nil
	}
	if r.read >= searchTotalBudget {
		r.note = fmt.Sprintf("[search stopped: read %d MiB]", searchTotalBudget>>20)
		return fs.SkipAll
	}
	n, size := searchFile(&r.out, r.re, path, rel, maxSearchMatches-r.matches)
	r.matches += n
	r.read += size
	if r.matches >= maxSearchMatches {
		return fs.SkipAll
	}
	return nil
}

// finish turns the walk result into Search's return values; parent is the
// caller's context, so a caller cancel stays an error while a timeout only
// adds a note.
func (r *searchRun) finish(walkErr error, parent context.Context) (string, int, error) {
	if walkErr != nil {
		if parent.Err() != nil {
			return "", 0, parent.Err()
		}
		r.note = "[search stopped: time limit]"
	}
	if r.note != "" {
		r.out.WriteString(r.note + "\n")
	}
	return r.out.String(), r.matches, nil
}

// searchFile redacts the whole file once, then splits it into lines and
// matches those, so the redactor sees every secret in full before any line is
// cut. It returns the match count and the bytes read.
func searchFile(out *strings.Builder, re *regexp.Regexp, path, rel string, budget int) (int, int64) {
	fileBytes, err := readCapped(path, maxSearchFileBytes)
	if err != nil || isBinary(fileBytes) {
		return 0, int64(len(fileBytes))
	}
	n := 0
	for i, line := range strings.Split(Redact(string(fileBytes)), "\n") {
		if n >= budget {
			break
		}
		if re.MatchString(line) {
			line = strings.TrimRight(line, "\r")
			if len(line) > maxSearchLineLen {
				line = strings.ToValidUTF8(line[:maxSearchLineLen], "") + "..."
			}
			fmt.Fprintf(out, "%s:%d: %s\n", rel, i+1, line)
			n++
		}
	}
	return n, int64(len(fileBytes))
}

// Change is a proposed file modification, computed before anything is written.
type Change struct {
	Rel, Abs string
	Old, New []byte
	Existed  bool
	Mode     fs.FileMode
	// Secret marks a file the user approved even though it looks like it holds
	// credentials; its edit errors stay generic.
	Secret bool
}

func (c Change) Diff() string { return UnifiedDiff(c.Rel, string(c.Old), string(c.New)) }

func (t *Tools) loadForEdit(p string, allowSecret bool) (Change, error) {
	abs, err := t.SB.ResolveWrite(p)
	if err != nil {
		return Change{}, err
	}
	c := Change{Rel: t.SB.Rel(abs), Abs: abs, Mode: 0o666}
	if IsSecretPath(p) || IsSecretPath(c.Rel) {
		if !allowSecret {
			return Change{}, &SecretError{Path: c.Rel}
		}
		c.Secret = true
	}
	info, err := os.Stat(abs)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return c, nil
	case err != nil:
		return c, fmt.Errorf("cannot stat %s: %w", c.Rel, err)
	case !info.Mode().IsRegular():
		return c, fmt.Errorf("%s is not a regular file", c.Rel)
	case info.Size() > maxEditFileBytes:
		return c, fmt.Errorf("%s is larger than %d KiB; edit it by hand", c.Rel, maxEditFileBytes>>10)
	}
	if c.Old, err = os.ReadFile(abs); err != nil {
		return c, fmt.Errorf("cannot read %s: %w", c.Rel, err)
	}
	if isBinary(c.Old) {
		return c, fmt.Errorf("%s is a binary file; it will not be changed", c.Rel)
	}
	c.Existed, c.Mode = true, info.Mode().Perm()
	return c, nil
}

func checkNewText(text string) error {
	if len(text) > maxWriteBytes {
		return fmt.Errorf("content is larger than %d KiB", maxWriteBytes>>10)
	}
	if strings.Contains(text, redactionMarker) {
		return errors.New("content contains the " + redactionMarker + " marker; secrets are hidden from you, so do not write that text back")
	}
	return nil
}

// planWrite prepares a full-file write. Unless allowSecret is set, a secrets-like
// target is refused with a *SecretError.
func (t *Tools) planWrite(p, content string, allowSecret bool) (Change, error) {
	if err := checkNewText(content); err != nil {
		return Change{}, err
	}
	c, err := t.loadForEdit(p, allowSecret)
	if err != nil {
		return Change{}, err
	}
	c.New = []byte(content)
	return c, nil
}

// planReplace prepares an exact, unique text replacement. Unless allowSecret is
// set, a secrets-like target is refused with a *SecretError.
func (t *Tools) planReplace(p, old, new string, allowSecret bool) (Change, error) {
	if err := checkNewText(new); err != nil {
		return Change{}, err
	}
	c, err := t.loadForEdit(p, allowSecret)
	if err != nil {
		return Change{}, err
	}
	if !c.Existed {
		return Change{}, fmt.Errorf("%s does not exist; use write_file to create it", c.Rel)
	}
	switch n := strings.Count(string(c.Old), old); {
	case c.Secret && n != 1:
		return Change{}, fmt.Errorf("the edit could not be applied to %s", c.Rel)
	case n == 0:
		return Change{}, fmt.Errorf("\"old\" text was not found in %s; read the file again and copy the text exactly", c.Rel)
	case n > 1:
		return Change{}, fmt.Errorf("\"old\" text matches %d places in %s; include more surrounding lines so it matches once", n, c.Rel)
	}
	c.New = []byte(strings.Replace(string(c.Old), old, new, 1))
	return c, nil
}

// Apply backs up the original and writes the change atomically. It returns the
// backup path ("" for a new file).
func (t *Tools) Apply(c Change) (string, error) {
	if err := t.stillResolves(c); err != nil {
		return "", err
	}
	if err := t.stillMatches(c); err != nil {
		return "", err
	}
	backup := ""
	if c.Existed {
		var err error
		if backup, err = t.backup(c); err != nil {
			return "", fmt.Errorf("cannot back up %s, so it was not changed: %w", c.Rel, err)
		}
	}
	if err := os.MkdirAll(filepath.Dir(c.Abs), 0o755); err != nil {
		return "", fmt.Errorf("cannot create folder for %s: %w", c.Rel, err)
	}
	if err := writeAtomic(c); err != nil {
		return "", err
	}
	return backup, nil
}

// stillResolves re-resolves the planned path: a directory swapped for a link
// between planning and applying must not redirect the write.
func (t *Tools) stillResolves(c Change) error {
	abs, err := t.SB.ResolveWrite(c.Rel)
	if err != nil {
		return fmt.Errorf("%s can no longer be written: %w", c.Rel, err)
	}
	if abs != c.Abs {
		return fmt.Errorf("%s now resolves to a different location than planned; read it again", c.Rel)
	}
	return nil
}

func (t *Tools) stillMatches(c Change) error {
	cur, err := os.ReadFile(c.Abs)
	switch {
	case !c.Existed && err == nil:
		return fmt.Errorf("%s was created after the change was proposed", c.Rel)
	case c.Existed && (err != nil || !bytes.Equal(cur, c.Old)):
		return fmt.Errorf("%s changed after the change was proposed; read it again", c.Rel)
	}
	return nil
}

func (t *Tools) backup(c Change) (string, error) {
	if t.BackupDir == "" {
		return "", errors.New("no backup directory")
	}
	dest := filepath.Join(t.BackupDir, filepath.FromSlash(c.Rel))
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		return "", err
	}
	for n := 2; ; n++ {
		f, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			_, werr := f.Write(c.Old)
			if cerr := f.Close(); werr == nil {
				werr = cerr
			}
			if werr != nil {
				_ = os.Remove(dest)
				return "", werr
			}
			return dest, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return "", err
		}
		dest = filepath.Join(t.BackupDir, filepath.FromSlash(c.Rel)) + fmt.Sprintf(".%d", n)
	}
}

// RestoreHint is the shell command that puts a backup back, quoted for the
// shell of this platform.
func RestoreHint(abs, backup string) string {
	return restoreHintFor(runtime.GOOS, abs, backup)
}

func restoreHintFor(goos, abs, backup string) string {
	if goos == "windows" {
		return fmt.Sprintf("Copy-Item -LiteralPath %s -Destination %s -Force", psQuote(backup), psQuote(abs))
	}
	return fmt.Sprintf("cp -- %s %s", posixQuote(backup), posixQuote(abs))
}

func posixQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// psQuote single-quotes for PowerShell, which also treats the typographic
// single quotes as quote characters; each is doubled.
func psQuote(s string) string {
	var b strings.Builder
	b.WriteByte('\'')
	for _, r := range s {
		b.WriteRune(r)
		switch r {
		case '\'', '‘', '’', '‚', '‛':
			b.WriteRune(r)
		}
	}
	b.WriteByte('\'')
	return b.String()
}

// createTemp makes a fresh ".muse-*.tmp" file next to the target. perm goes
// through the umask, like any new file.
func createTemp(dir string, perm fs.FileMode) (*os.File, error) {
	for range 100 {
		var raw [6]byte
		if _, err := rand.Read(raw[:]); err != nil {
			return nil, err
		}
		name := filepath.Join(dir, ".muse-"+hex.EncodeToString(raw[:])+".tmp")
		f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
		if !errors.Is(err, fs.ErrExist) {
			return f, err
		}
	}
	return nil, errors.New("no free temporary file name")
}

// writeAtomic replaces the target through a temporary file in the same
// directory. An existing file keeps its permission bits (Unix); a new one gets
// 0666 minus the umask, or 0600 when it looks like a secrets file. Apply runs
// only after the user approved this write, which is what allows clearing the
// Windows read-only attribute of the target.
func writeAtomic(c Change) (err error) {
	perm := fs.FileMode(0o600)
	if !c.Existed && !c.Secret {
		perm = 0o666
	}
	tempFile, err := createTemp(filepath.Dir(c.Abs), perm)
	if err != nil {
		return fmt.Errorf("cannot create temporary file: %w", err)
	}
	name := tempFile.Name()
	defer func() {
		if err != nil {
			_ = tempFile.Close()
			_ = os.Remove(name)
		}
	}()
	if c.Existed && runtime.GOOS != "windows" {
		if err := tempFile.Chmod(c.Mode); err != nil {
			return fmt.Errorf("cannot set permissions on %s: %w", c.Rel, err)
		}
	}
	if _, err := tempFile.Write(c.New); err != nil {
		return fmt.Errorf("cannot write %s: %w", c.Rel, err)
	}
	if err := tempFile.Sync(); err != nil {
		return fmt.Errorf("cannot sync %s: %w", c.Rel, err)
	}
	if err := tempFile.Close(); err != nil {
		return fmt.Errorf("cannot write %s: %w", c.Rel, err)
	}
	if c.Existed && runtime.GOOS == "windows" && c.Mode&0o200 == 0 {
		if err := os.Chmod(c.Abs, 0o666); err != nil {
			return fmt.Errorf("%s is read-only and the read-only flag could not be cleared: %w", c.Rel, err)
		}
	}
	if err := os.Rename(name, c.Abs); err != nil {
		return fmt.Errorf("cannot replace %s: %w", c.Rel, err)
	}
	return nil
}
