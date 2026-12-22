package agent

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func newTestTools(t *testing.T) *Tools {
	t.Helper()
	sb := newTestSandbox(t, false)
	return &Tools{SB: sb, BackupDir: filepath.Join(t.TempDir(), "agent-backups", "t1"), Environ: ScrubEnv(os.Environ())}
}

func put(t *testing.T, tl *Tools, rel, content string) string {
	t.Helper()
	p := filepath.Join(tl.SB.Root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestReadFile(t *testing.T) {
	tl := newTestTools(t)
	put(t, tl, "a.go", "package a\n// token = \"ghp_"+"abcdefghijklmnopqrstuvwxyz0123456789\"\n")
	put(t, tl, "big.txt", strings.Repeat("x", MaxReadBytes+500))
	put(t, tl, "bin.dat", "abc\x00def")
	put(t, tl, "latin.txt", "caf\xe9 \xff\xfe broken utf8 \xe9\xe9\xe9\xe9")
	put(t, tl, "empty.txt", "")

	text, size, err := tl.ReadFile("a.go", false)
	if err != nil || strings.Contains(text, "ghp_") || size == 0 {
		t.Fatalf("redacted read: %q %d %v", text, size, err)
	}
	if text, _, err = tl.ReadFile("big.txt", false); err != nil || !strings.Contains(text, "[truncated") || len(text) > MaxReadBytes+200 {
		t.Fatalf("truncation: len=%d err=%v", len(text), err)
	}
	for _, name := range []string{"bin.dat", "latin.txt"} {
		if _, _, err = tl.ReadFile(name, false); err == nil || !strings.Contains(err.Error(), "binary") {
			t.Errorf("%s should be refused as binary, got %v", name, err)
		}
	}
	if _, _, err = tl.ReadFile("sub", false); err == nil {
		t.Error("missing file should fail")
	}
	if text, _, err = tl.ReadFile("empty.txt", false); err != nil || text != "" {
		t.Errorf("empty file: %q %v", text, err)
	}
	if err = os.Mkdir(filepath.Join(tl.SB.Root, "dir"), 0o755); err == nil {
		if _, _, err = tl.ReadFile("dir", false); err == nil {
			t.Error("a directory is not a readable file")
		}
	}
}

func TestReadFileSecretGuard(t *testing.T) {
	tl := newTestTools(t)
	put(t, tl, ".env", "DB=1\n")
	put(t, tl, "deploy/server.key", "KEY")
	for _, name := range []string{".env", "deploy/server.key", "./.ENV"} {
		_, _, err := tl.ReadFile(name, false)
		var secret *SecretError
		if !errors.As(err, &secret) {
			t.Errorf("%s: want SecretError, got %v", name, err)
		}
	}
	if text, _, err := tl.ReadFile(".env", true); err != nil || text != "DB=1\n" {
		t.Errorf("approved secret read: %q %v", text, err)
	}
}

func TestListDirAndSearch(t *testing.T) {
	tl := newTestTools(t)
	put(t, tl, "a.go", "func Alpha() {}\nfunc Beta() {}\n")
	put(t, tl, "sub/b.go", "func Gamma() {}\n")
	put(t, tl, ".git/config", "func hidden() {}\n")
	put(t, tl, ".env", "func secret() {}\n")
	put(t, tl, "bin.dat", "func \x00binary")
	put(t, tl, "secret-token.go", "const t = \"ghp_"+"abcdefghijklmnopqrstuvwxyz0123456789\" // func Leak\n")

	list, n, err := tl.ListDir(".")
	if err != nil || n < 4 || !strings.Contains(list, "sub/") || !strings.Contains(list, "a.go") {
		t.Fatalf("list: %q %d %v", list, n, err)
	}
	out, matches, err := tl.Search(t.Context(), `func \w+`, ".")
	if err != nil {
		t.Fatal(err)
	}
	if matches != 4 {
		t.Errorf("matches = %d, want 4:\n%s", matches, out)
	}
	for _, bad := range []string{"hidden", "secret()", "binary", "ghp_"} {
		if strings.Contains(out, bad) {
			t.Errorf("search output leaked %q:\n%s", bad, out)
		}
	}
	if !strings.Contains(out, "sub/b.go:1:") {
		t.Errorf("want rel path with line number:\n%s", out)
	}
	if _, _, err = tl.Search(t.Context(), `(`, "."); err == nil {
		t.Error("invalid regexp should fail")
	}
	if _, _, err = tl.Search(t.Context(), `x`, "../.."); err == nil {
		t.Error("search must stay in the root")
	}
}

func TestSearchMatchCap(t *testing.T) {
	tl := newTestTools(t)
	put(t, tl, "many.txt", strings.Repeat("hit\n", 500))
	_, n, err := tl.Search(t.Context(), "hit", ".")
	if err != nil || n != maxSearchMatches {
		t.Fatalf("n=%d err=%v", n, err)
	}
}

func TestPlanReplace(t *testing.T) {
	tl := newTestTools(t)
	put(t, tl, "f.go", "one\ntwo\ntwo\nthree\n")
	if _, err := tl.PlanReplace("f.go", "missing", "x"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Errorf("zero matches: %v", err)
	}
	if _, err := tl.PlanReplace("f.go", "two", "x"); err == nil || !strings.Contains(err.Error(), "2 places") {
		t.Errorf("two matches: %v", err)
	}
	if _, err := tl.PlanReplace("nope.go", "a", "b"); err == nil {
		t.Error("replace on a missing file should fail")
	}
	c, err := tl.PlanReplace("f.go", "one", "ONE")
	if err != nil || string(c.New) != "ONE\ntwo\ntwo\nthree\n" {
		t.Fatalf("%q %v", c.New, err)
	}
	if !strings.Contains(c.Diff(), "-one") || !strings.Contains(c.Diff(), "+ONE") {
		t.Errorf("diff: %s", c.Diff())
	}
}

func TestPlanRejectsRedactionMarkerAndGit(t *testing.T) {
	tl := newTestTools(t)
	put(t, tl, "f.go", "x\n")
	if _, err := tl.PlanWrite("f.go", "key = [REDACTED]"); err == nil {
		t.Error("write containing the marker must fail")
	}
	if _, err := tl.PlanReplace("f.go", "x", "[REDACTED]"); err == nil {
		t.Error("replace containing the marker must fail")
	}
	if _, err := tl.PlanWrite(".git/hooks/pre-commit", "#!/bin/sh"); err == nil {
		t.Error("writing into .git must fail")
	}
	if _, err := tl.PlanWrite("../escape.txt", "x"); err == nil {
		t.Error("writing outside the root must fail")
	}
	if _, err := tl.PlanWrite("big.txt", strings.Repeat("x", maxWriteBytes+1)); err == nil {
		t.Error("oversized write must fail")
	}
	put(t, tl, "b.bin", "a\x00b")
	if _, err := tl.PlanWrite("b.bin", "text"); err == nil {
		t.Error("overwriting a binary file must fail")
	}
}

func TestApplyBacksUpAndKeepsMode(t *testing.T) {
	tl := newTestTools(t)
	path := put(t, tl, "run.sh", "old\n")
	if runtime.GOOS != "windows" {
		if err := os.Chmod(path, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	c, err := tl.PlanWrite("run.sh", "new\n")
	if err != nil {
		t.Fatal(err)
	}
	backup, err := tl.Apply(c)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); string(got) != "new\n" {
		t.Errorf("file = %q", got)
	}
	if got, _ := os.ReadFile(backup); string(got) != "old\n" {
		t.Errorf("backup = %q", got)
	}
	if !strings.HasPrefix(backup, tl.BackupDir) {
		t.Errorf("backup %q not under %q", backup, tl.BackupDir)
	}
	if runtime.GOOS != "windows" {
		if info, _ := os.Stat(path); info.Mode().Perm() != 0o750 {
			t.Errorf("mode = %v, want 0750", info.Mode().Perm())
		}
	}
	if hint := RestoreHint(path, backup); !strings.Contains(hint, backup) {
		t.Errorf("hint = %q", hint)
	}
	leftovers, _ := filepath.Glob(filepath.Join(tl.SB.Root, ".*.tmp"))
	if len(leftovers) != 0 {
		t.Errorf("temp files left behind: %v", leftovers)
	}

	// A second change to the same file must not overwrite the first backup.
	c2, _ := tl.PlanWrite("run.sh", "newer\n")
	backup2, err := tl.Apply(c2)
	if err != nil || backup2 == backup {
		t.Fatalf("second backup %q err %v", backup2, err)
	}
	if got, _ := os.ReadFile(backup); string(got) != "old\n" {
		t.Errorf("first backup was overwritten: %q", got)
	}
}

func TestApplyCreatesNewFileAndDirs(t *testing.T) {
	tl := newTestTools(t)
	c, err := tl.PlanWrite("pkg/deep/new.go", "package deep\n")
	if err != nil || c.Existed {
		t.Fatal(err)
	}
	backup, err := tl.Apply(c)
	if err != nil || backup != "" {
		t.Fatalf("backup %q err %v", backup, err)
	}
	if got, _ := os.ReadFile(filepath.Join(tl.SB.Root, "pkg", "deep", "new.go")); string(got) != "package deep\n" {
		t.Errorf("content %q", got)
	}
}

func TestApplyRefusesStaleChange(t *testing.T) {
	tl := newTestTools(t)
	path := put(t, tl, "f.txt", "v1\n")
	c, _ := tl.PlanWrite("f.txt", "v2\n")
	if err := os.WriteFile(path, []byte("edited meanwhile\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := tl.Apply(c); err == nil {
		t.Fatal("stale change must be refused")
	}
	if got, _ := os.ReadFile(path); !bytes.Equal(got, []byte("edited meanwhile\n")) {
		t.Errorf("file was clobbered: %q", got)
	}
	fresh, _ := tl.PlanWrite("later.txt", "x")
	put(t, tl, "later.txt", "appeared")
	if _, err := tl.Apply(fresh); err == nil {
		t.Error("a file that appeared after planning must be refused")
	}
}

func TestApplyWithoutBackupDirRefusesOverwrite(t *testing.T) {
	tl := newTestTools(t)
	tl.BackupDir = ""
	path := put(t, tl, "f.txt", "keep\n")
	c, _ := tl.PlanWrite("f.txt", "new\n")
	if _, err := tl.Apply(c); err == nil {
		t.Fatal("overwrite without a backup must fail")
	}
	if got, _ := os.ReadFile(path); string(got) != "keep\n" {
		t.Errorf("file changed: %q", got)
	}
}

func TestRestoreHintQuoting(t *testing.T) {
	got := restoreHintFor("linux", "/w/it's here/a.txt", "/bk/a b.txt")
	if want := `cp -- '/bk/a b.txt' '/w/it'\''s here/a.txt'`; got != want {
		t.Errorf("posix: %s", got)
	}
	got = restoreHintFor("windows", `C:\w\it's\a.txt`, `C:\bk\a b.txt`)
	if want := `Copy-Item -LiteralPath 'C:\bk\a b.txt' -Destination 'C:\w\it''s\a.txt' -Force`; got != want {
		t.Errorf("windows: %s", got)
	}
	if got := restoreHintFor("windows", "a\u2019b", "c"); !strings.Contains(got, "'a\u2019\u2019b'") {
		t.Errorf("typographic quote not doubled: %s", got)
	}
}

func TestWriteAtomicCleansTempOnFailureAndNewFileModes(t *testing.T) {
	tl := newTestTools(t)
	dir := filepath.Join(tl.SB.Root, "target")
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	err := writeAtomic(Change{Rel: "target", Abs: dir, New: []byte("x")})
	if err == nil {
		t.Fatal("renaming a file over a directory should fail")
	}
	left, _ := filepath.Glob(filepath.Join(tl.SB.Root, ".muse-*.tmp"))
	if len(left) != 0 {
		t.Fatalf("temp file left behind: %v", left)
	}
	if runtime.GOOS == "windows" {
		return
	}
	c, err := tl.PlanWrite("new.txt", "x")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tl.Apply(c); err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(c.Abs)
	if info.Mode().Perm()&^0o666 != 0 {
		t.Errorf("new file mode %v exceeds 0666", info.Mode().Perm())
	}
	sc, err := tl.planWrite(".env", "K=1\n", true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tl.Apply(sc); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(sc.Abs); info.Mode().Perm() != 0o600 {
		t.Errorf("new secrets file mode %v", info.Mode().Perm())
	}
}

func TestWriteReplacesReadOnlyFileWhenApproved(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("read-only attribute handling is Windows-specific")
	}
	tl := newTestTools(t)
	path := put(t, tl, "ro.txt", "old\n")
	if err := os.Chmod(path, 0o444); err != nil {
		t.Fatal(err)
	}
	c, err := tl.PlanWrite("ro.txt", "new\n")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tl.Apply(c); err != nil {
		t.Fatalf("approved write to a read-only file: %v", err)
	}
	if got, _ := os.ReadFile(path); string(got) != "new\n" {
		t.Fatalf("got %q", got)
	}
}

func TestSearchSkipsGitDirsInAnyCase(t *testing.T) {
	tl := newTestTools(t)
	put(t, tl, ".GIT/config", "needle\n")
	put(t, tl, ".Git/config", "needle\n")
	put(t, tl, "src/a.txt", "needle\n")
	out, n, err := tl.Search(t.Context(), "needle", ".")
	if err != nil || n != 1 || strings.Contains(out, "config") {
		t.Fatalf("n=%d err=%v\n%s", n, err, out)
	}
}
