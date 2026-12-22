package cli

import (
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Furtsy/musechat/internal/skill"
)

func TestInstallSkillFile(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "musechat", "SKILL.md")
	status, err := installSkillFile(target, skill.Content)
	if err != nil {
		t.Fatalf("first install: %v", err)
	}
	if status != "installed" {
		t.Fatalf("first status = %q, want installed", status)
	}
	got, err := os.ReadFile(target)
	if err != nil || string(got) != string(skill.Content) {
		t.Fatalf("installed content mismatch: err=%v", err)
	}
	status, err = installSkillFile(target, skill.Content)
	if err != nil || status != "current" {
		t.Fatalf("second install status=%q err=%v, want current", status, err)
	}
	status, err = installSkillFile(target, append(append([]byte{}, skill.Content...), '\n'))
	if err != nil || status != "updated" {
		t.Fatalf("updated install status=%q err=%v, want updated", status, err)
	}
}

func TestSkillCommandInstallsUnderMusechat(t *testing.T) {
	root := t.TempDir()
	f := flags{values: map[string]string{"dir": root}, bools: map[string]bool{}}
	if err := skillCommand([]string{"install"}, f); err != nil {
		t.Fatalf("skill install: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(root, "musechat", "SKILL.md"))
	if err != nil || string(got) != string(skill.Content) {
		t.Fatalf("installed skill mismatch: %v", err)
	}
	if err := skillCommand([]string{"bogus"}, f); err == nil {
		t.Fatal("unknown skill action should fail")
	}
}

func captureSkillStdout(t *testing.T, fn func() error) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	runErr := fn()
	_ = w.Close()
	os.Stdout = old
	data, readErr := io.ReadAll(r)
	_ = r.Close()
	if runErr != nil {
		t.Fatalf("command: %v", runErr)
	}
	if readErr != nil {
		t.Fatalf("read stdout: %v", readErr)
	}
	return string(data)
}

func TestSkillPathHonorsDir(t *testing.T) {
	root := t.TempDir()
	f := flags{values: map[string]string{"dir": root}, bools: map[string]bool{}}
	out := captureSkillStdout(t, func() error { return skillCommand([]string{"path"}, f) })
	want := filepath.Join(root, "musechat", "SKILL.md")
	if got := strings.TrimSpace(out); got != want {
		t.Fatalf("skill path = %q, want %q", got, want)
	}
}

func TestInstallSkillFileMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits are not enforced on Windows")
	}
	root := t.TempDir()
	target := filepath.Join(root, "musechat", "SKILL.md")
	if _, err := installSkillFile(target, skill.Content); err != nil {
		t.Fatalf("first install: %v", err)
	}
	info, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o644 {
		t.Fatalf("installed mode = %o, want 644", mode)
	}
	// Updating an existing file must also land at 0644.
	if err := os.Chmod(target, 0o600); err != nil {
		t.Fatal(err)
	}
	updated := append(append([]byte{}, skill.Content...), '\n')
	if status, err := installSkillFile(target, updated); err != nil || status != "updated" {
		t.Fatalf("update status=%q err=%v", status, err)
	}
	info, err = os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o644 {
		t.Fatalf("updated mode = %o, want 644", mode)
	}
	// Re-installing identical content also repairs an older 0600 mode.
	if err := os.Chmod(target, 0o600); err != nil {
		t.Fatal(err)
	}
	if status, err := installSkillFile(target, updated); err != nil || status != "current" {
		t.Fatalf("reinstall status=%q err=%v", status, err)
	}
	info, err = os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o644 {
		t.Fatalf("current mode = %o, want 644", mode)
	}
}
