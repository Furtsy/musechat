//go:build windows

package agent

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func junctionOrSkip(t *testing.T, target, link string) {
	t.Helper()
	out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput()
	if err != nil {
		t.Skipf("junctions unavailable: %v (%s)", err, strings.TrimSpace(string(out)))
	}
}

// TestJunctionEscapesWindows uses a reparse point directly: unlike os.Symlink
// (which needs a privilege) junctions work for any user, so this test runs on
// stock Windows CI.
func TestJunctionEscapesWindows(t *testing.T) {
	sb := newTestSandbox(t, true)
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("s"), 0o600); err != nil {
		t.Fatal(err)
	}
	junctionOrSkip(t, outside, filepath.Join(sb.Root, "link"))
	for _, p := range []string{"link", "link/secret.txt", "link/new.txt", "link/sub/deeper"} {
		if got, err := sb.Resolve(p); err == nil {
			t.Errorf("Resolve(%q) = %q, want rejection", p, got)
		}
		if _, err := sb.ResolveWrite(p); err == nil {
			t.Errorf("ResolveWrite(%q) should be rejected", p)
		}
	}
}

func TestJunctionInsideRootWindows(t *testing.T) {
	sb := newTestSandbox(t, true)
	real := filepath.Join(sb.Root, "real")
	if err := os.MkdirAll(real, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(real, "a.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	junctionOrSkip(t, real, filepath.Join(sb.Root, "alias"))
	got, err := sb.Resolve("alias/a.txt")
	if err != nil {
		t.Fatalf("junction inside the root should resolve: %v", err)
	}
	if !within(sb.Root, got, true) {
		t.Fatalf("Resolve returned %q outside the root", got)
	}
}

// TestUNCAndDevicePathsFailClosed proves these paths are answered from the
// lexical check, without a resolver call that could block on SMB or a device.
func TestUNCAndDevicePathsFailClosed(t *testing.T) {
	sb := newTestSandbox(t, true)
	bad := []string{
		`\\localhost\C$\Windows\win.ini`,
		`\\127.0.0.1\C$\Windows\win.ini`,
		`\\server\share\x`,
		`\\?\C:\Windows\win.ini`,
		`\\?\UNC\localhost\C$\Windows\win.ini`,
		`\\.\PhysicalDrive0`,
		`\\.\C:\Windows`,
	}
	for _, p := range bad {
		done := make(chan error, 1)
		go func(p string) {
			_, err := sb.Resolve(p)
			done <- err
		}(p)
		select {
		case err := <-done:
			if err == nil {
				t.Errorf("Resolve(%q) succeeded, want rejection", p)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("Resolve(%q) blocked; it must not touch the network or a device", p)
		}
	}
}

// shortPath returns the 8.3 form of path, or ok=false when short names are
// disabled on this volume.
func shortPath(t *testing.T, path string) (string, bool) {
	t.Helper()
	out, err := exec.Command("cmd", "/c", `for %I in ("`+path+`") do @echo %~sI`).Output()
	if err != nil {
		return "", false
	}
	short := strings.TrimSpace(string(out))
	if short == "" || short == path || !strings.Contains(short, "~") {
		return "", false
	}
	return short, true
}

func TestShortNameOutsideRootWindows(t *testing.T) {
	sb := newTestSandbox(t, true)
	outside := t.TempDir()
	dir := filepath.Join(outside, "Longer Outside Directory Name")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "secret.txt"), []byte("s"), 0o600); err != nil {
		t.Fatal(err)
	}
	short, ok := shortPath(t, dir)
	if !ok {
		t.Skip("8.3 short names are disabled on this volume")
	}
	for _, p := range []string{short, filepath.Join(short, "secret.txt")} {
		if got, err := sb.Resolve(p); err == nil {
			t.Errorf("Resolve(%q) = %q, want rejection", p, got)
		}
	}
	if base := filepath.Base(short); shortNameRe.MatchString(base) || strings.Contains(base, "~") {
		if _, err := sb.Resolve(base); err == nil {
			t.Errorf("relative short name %q should be rejected", base)
		}
	}
}

func TestShortNameInsideRootWindows(t *testing.T) {
	sb := newTestSandbox(t, true)
	dir := filepath.Join(sb.Root, "Longer Inside Directory Name")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	short, ok := shortPath(t, dir)
	if !ok {
		t.Skip("8.3 short names are disabled on this volume")
	}
	// An absolute short name is accepted only when it resolves inside the
	// root; the relative form is rejected outright.
	got, err := sb.Resolve(short)
	if err == nil && !within(sb.Root, got, true) {
		t.Fatalf("Resolve(%q) = %q outside the root", short, got)
	}
	if _, err := sb.Resolve(filepath.Base(short)); err == nil {
		t.Errorf("relative short name %q should be rejected", filepath.Base(short))
	}
}

func TestLongPathInsideRootWindows(t *testing.T) {
	sb := newTestSandbox(t, true)
	parts := make([]string, 0, 6)
	parts = append(parts, sb.Root)
	for i := 0; i < 5; i++ {
		parts = append(parts, "deep-"+strings.Repeat("x", 48)+string(rune('a'+i)))
	}
	dir := filepath.Join(parts...)
	if len(dir) <= 260 {
		t.Fatalf("test path is only %d characters", len(dir))
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("cannot create a long path: %v", err)
	}
	rel := strings.TrimPrefix(dir, sb.Root+string(filepath.Separator))
	got, err := sb.Resolve(rel)
	if err != nil {
		t.Fatalf("Resolve(relative long path): %v", err)
	}
	if !within(sb.Root, got, true) {
		t.Fatalf("long path resolved outside the root: %q", got)
	}
	if got, err := sb.Resolve(dir); err != nil {
		t.Fatalf("Resolve(absolute long path): %v", err)
	} else if !within(sb.Root, got, true) {
		t.Fatalf("absolute long path resolved outside the root: %q", got)
	}
	if _, err := sb.Resolve(rel + `\..\..\..\..\..\..\outside`); err == nil {
		t.Error("a long path escaping with .. should be rejected")
	}
	// The device namespace must never yield a path outside the root: either
	// form is rejected, or it comes back inside the root.
	if got, err := sb.Resolve(`\\?\` + dir); err == nil && !within(sb.Root, got, true) {
		t.Fatalf(`Resolve(\\?\%s) = %q outside the root`, dir, got)
	}
	if _, err := sb.Resolve(`\\?\` + filepath.Dir(filepath.Dir(sb.Root)) + `\outside`); err == nil {
		t.Error(`an absolute \\?\ path outside the root should be rejected`)
	}
}

func TestSafeCommandsDoNotFollowJunctionsWindows(t *testing.T) {
	tl := newTestTools(t)
	gitRepo(t, tl, map[string]string{"a.txt": "one", "j/f.txt": "one"})
	a := safeApprover(t, tl)
	for _, c := range []string{"ls j", "dir j", "git diff j", "git diff"} {
		if dec, why := a.Command(c); dec != Yes {
			t.Errorf("%q denied before the junction: %s", c, why)
		}
	}
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "f.txt"), []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	j := filepath.Join(tl.SB.Root, "j")
	if err := os.RemoveAll(j); err != nil {
		t.Fatal(err)
	}
	junctionOrSkip(t, outside, j)
	for _, c := range []string{"ls j", "dir j", "ls -la j/sub", "git diff j", "git diff j/f.txt", "git diff", "git diff --stat HEAD", "dir a/s"} {
		if dec, _ := a.Command(c); dec != No {
			t.Errorf("%q approved although it leaves the workspace", c)
		}
	}
	if dec, _ := a.Command("git diff a.txt"); dec != Yes {
		t.Error("a diff of an ordinary file stays safe")
	}
}
