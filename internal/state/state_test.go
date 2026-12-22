package state

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestSaveLoadAndClear(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	st := Empty()
	st.Cookies["hatch_sess"] = "secret"
	st.AccessToken = "token"
	st.CurrentSession = "session-1"
	if err := Save(&st); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Cookies["hatch_sess"] != "secret" || loaded.AccessToken != "token" || loaded.CurrentSession != "session-1" {
		t.Fatalf("loaded = %#v", loaded)
	}
	if loaded.CreatedAt != st.CreatedAt {
		t.Fatalf("created_at changed: %q != %q", loaded.CreatedAt, st.CreatedAt)
	}
	cleared := Clear(loaded)
	if cleared.AccessToken != "" || cleared.Cookies["hatch_sess"] != "" {
		t.Fatalf("clear did not remove credentials: %#v", cleared)
	}
	if cleared.CreatedAt != loaded.CreatedAt {
		t.Fatal("clear did not preserve created_at")
	}
	loaded.ViewerID = "second"
	if err := Save(&loaded); err != nil {
		t.Fatalf("second save: %v", err)
	}
	again, err := Load()
	if err != nil || again.ViewerID != "second" {
		t.Fatalf("reload = %#v, err = %v", again, err)
	}
}

func TestEnsureDirEnforcesPrivateMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permissions only")
	}
	dir := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	if err := EnsureDir(dir); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o700 {
		t.Fatalf("mode = %04o", got)
	}
}

func TestSaveUsesPrivateFileMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permissions only")
	}
	dir := t.TempDir()
	t.Setenv("MUSE_STATE_DIR", dir)
	if err := Save(ptr(Empty())); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(dir, "session.json"))
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("mode = %04o", got)
	}
}

func ptr(s State) *State { return &s }

func TestCorruptStateIsRejected(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("MUSE_STATE_DIR", dir)
	if err := os.WriteFile(filepath.Join(dir, "session.json"), []byte("[]"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(); err == nil {
		t.Fatal("array state was accepted")
	}
	if err := os.WriteFile(filepath.Join(dir, "session.json"), []byte("null"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(); err == nil {
		t.Fatal("null state was accepted")
	}
}

func TestPublicStateDoesNotExposeSecrets(t *testing.T) {
	st := Empty()
	st.Cookies["hatch_sess"] = "secret"
	st.AccessToken = "token"
	st.ViewerID = "viewer"
	public := PublicState(st)
	if !public.LoggedIn || public.ViewerID != "viewer" {
		t.Fatalf("public = %#v", public)
	}
}

func TestWriteFileAtomicReplacesAndLeavesNoTemp(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "file.json")
	for _, content := range []string{"first", "second"} {
		if err := WriteFileAtomic(path, []byte(content)); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(path)
		if err != nil || string(got) != content {
			t.Fatalf("content = %q err = %v", got, err)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("directory = %v err = %v", entries, err)
	}
}

func TestWriteFileAtomicFailsWithoutDirectory(t *testing.T) {
	if err := WriteFileAtomic(filepath.Join(t.TempDir(), "missing", "file"), []byte("x")); err == nil {
		t.Fatal("write into a missing directory succeeded")
	}
}

func TestLoadWrapsParseError(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("MUSE_STATE_DIR", dir)
	if err := os.WriteFile(filepath.Join(dir, "session.json"), []byte("  {broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Load()
	var syntaxErr *json.SyntaxError
	if !errors.As(err, &syntaxErr) {
		t.Fatalf("err = %v, want wrapped *json.SyntaxError", err)
	}
}

func TestLoggedIn(t *testing.T) {
	st := Empty()
	if st.LoggedIn() {
		t.Fatal("empty state reported as logged in")
	}
	st.Cookies["hatch_sess"] = "x"
	if !st.LoggedIn() {
		t.Fatal("cookie session not reported as logged in")
	}
	st = Empty()
	st.AccessToken = "t"
	if !st.LoggedIn() {
		t.Fatal("token session not reported as logged in")
	}
}

func TestLoadFileRejectsNewerSchema(t *testing.T) {
	file := filepath.Join(t.TempDir(), "session.json")
	if err := os.WriteFile(file, []byte(`{"version":99}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadFile(file); err == nil || !strings.Contains(err.Error(), "schema") {
		t.Fatalf("a newer state schema must be rejected, got %v", err)
	}
}
