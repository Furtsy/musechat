package agent

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func newTestSandbox(t *testing.T, win bool) *Sandbox {
	t.Helper()
	root := t.TempDir()
	sb, err := NewSandbox(root, SandboxOptions{Home: t.TempDir(), Windows: win})
	if err != nil {
		t.Fatal(err)
	}
	return sb
}

func TestResolveRejectsEscapes(t *testing.T) {
	sb := newTestSandbox(t, true)
	bad := []string{
		"../x", "a/../../x", "..", "a/..", `..\x`, `a\..\..\x`,
		"/etc/passwd", "//server/share/x", `\\server\share\x`, `\\?\C:\x`, `\\.\PhysicalDrive0`,
		`C:\Windows\win.ini`, "C:/Windows", "C:foo", "d:",
		"file.txt:stream", "a/b.txt:$DATA", "a/b::$DATA",
		"CON", "con", "con.txt", "sub/NUL.log", "AUX", "PRN.x", "COM1", "lpt9.txt", "CONIN$",
		"PROGRA~1/x", "docume~1", "trail.", "trail ", "dir./file",
		"a\x00b", "a\nb", "wild*card", "q?",
		filepath.Join(filepath.VolumeName(os.TempDir())+string(filepath.Separator), "definitely", "outside"),
	}
	for _, p := range bad {
		if got, err := sb.Resolve(p); err == nil {
			t.Errorf("Resolve(%q) = %q, want an error", p, got)
		}
	}
}

func TestResolveAccepts(t *testing.T) {
	sb := newTestSandbox(t, true)
	if err := os.MkdirAll(filepath.Join(sb.Root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	good := []string{"", ".", "./", "a.txt", "sub/a.txt", "./sub//a.txt", `sub\a.txt`, "new/dir/file.go", "console.go", "comx/f", "a~b.txt", ".gitignore",
		filepath.Join(sb.Root, "sub", "a.txt"), filepath.ToSlash(filepath.Join(sb.Root, "x.go"))}
	for _, p := range good {
		got, err := sb.Resolve(p)
		if err != nil {
			t.Errorf("Resolve(%q): %v", p, err)
			continue
		}
		if !within(sb.Root, got, sb.win) {
			t.Errorf("Resolve(%q) = %q outside root", p, got)
		}
	}
}

func TestResolveAbsoluteOutsideRoot(t *testing.T) {
	sb := newTestSandbox(t, false)
	other := t.TempDir()
	for _, p := range []string{other, filepath.Join(other, "f.txt"), sb.Root + "-sibling", filepath.Join(sb.Root, "..", "x")} {
		if _, err := sb.Resolve(p); err == nil {
			t.Errorf("Resolve(%q) succeeded, want rejection", p)
		}
	}
}

func TestWithinFoldsCaseForWindows(t *testing.T) {
	root := filepath.Join(string(filepath.Separator), "Work", "Proj")
	child := filepath.Join(string(filepath.Separator), "work", "PROJ", "a.go")
	if !within(root, child, true) {
		t.Error("case-insensitive within should accept")
	}
	if within(root, child, false) {
		t.Error("case-sensitive within should reject")
	}
	if within(root, root+"x", true) {
		t.Error("a sibling with the same prefix is not inside the root")
	}
}

func TestResolveCaseInsensitiveAbsoluteOnWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows only")
	}
	sb := newTestSandbox(t, true)
	if _, err := sb.Resolve(strings.ToUpper(sb.Root) + `\A.TXT`); err != nil {
		t.Fatalf("upper-cased root should resolve: %v", err)
	}
}

func symlinkOrSkip(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
}

// dirLinkOrSkip links a directory; on Windows without symlink rights it falls
// back to a junction, which Go resolves the same way.
func dirLinkOrSkip(t *testing.T, target, link string) {
	t.Helper()
	err := os.Symlink(target, link)
	if err != nil && runtime.GOOS == "windows" {
		err = exec.Command("cmd", "/c", "mklink", "/J", link, target).Run()
	}
	if err != nil {
		t.Skipf("directory links unavailable: %v", err)
	}
}

func TestDirectoryLinkEscapes(t *testing.T) {
	sb := newTestSandbox(t, false)
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("s"), 0o600); err != nil {
		t.Fatal(err)
	}
	dirLinkOrSkip(t, outside, filepath.Join(sb.Root, "link"))
	for _, p := range []string{"link", "link/secret.txt", "link/new.txt", "link/sub/deeper"} {
		if got, err := sb.Resolve(p); err == nil {
			t.Errorf("Resolve(%q) = %q, want rejection", p, got)
		}
		if _, err := sb.ResolveWrite(p); err == nil {
			t.Errorf("ResolveWrite(%q) should be rejected", p)
		}
	}
}

func TestFileSymlinkEscapes(t *testing.T) {
	sb := newTestSandbox(t, false)
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("s"), 0o600); err != nil {
		t.Fatal(err)
	}
	symlinkOrSkip(t, filepath.Join(outside, "secret.txt"), filepath.Join(sb.Root, "filelink"))
	symlinkOrSkip(t, filepath.Join(outside, "missing.txt"), filepath.Join(sb.Root, "dangling"))
	for _, p := range []string{"filelink", "dangling"} {
		if got, err := sb.Resolve(p); err == nil {
			t.Errorf("Resolve(%q) = %q, want rejection", p, got)
		}
		if _, err := sb.ResolveWrite(p); err == nil {
			t.Errorf("ResolveWrite(%q) should be rejected", p)
		}
	}
}

func TestSymlinkInsideRootAllowed(t *testing.T) {
	sb := newTestSandbox(t, false)
	if err := os.WriteFile(filepath.Join(sb.Root, "real.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	symlinkOrSkip(t, filepath.Join(sb.Root, "real.txt"), filepath.Join(sb.Root, "alias"))
	if _, err := sb.Resolve("alias"); err != nil {
		t.Fatalf("link inside the root should resolve: %v", err)
	}
}

func TestResolveWriteDeniesGitAndProtected(t *testing.T) {
	root := t.TempDir()
	state := filepath.Join(root, ".agentstate")
	sb, err := NewSandbox(root, SandboxOptions{Home: t.TempDir(), Windows: true, Protected: []string{state}})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{".git/config", ".git/hooks/pre-commit", ".GIT/HEAD", "sub/.git/x", ".git"} {
		if _, err := sb.ResolveWrite(p); err == nil {
			t.Errorf("ResolveWrite(%q) should be denied", p)
		}
	}
	if _, err := sb.Resolve(".git/HEAD"); err != nil {
		t.Errorf("reading .git is allowed: %v", err)
	}
	for _, p := range []string{".agentstate", ".agentstate/session.json", ".agentstate/agent-backups/x"} {
		if _, err := sb.Resolve(p); err == nil {
			t.Errorf("Resolve(%q) should be denied: it is the agent's own state", p)
		}
	}
	if _, err := sb.ResolveWrite(".gitignore"); err != nil {
		t.Errorf(".gitignore is a normal file: %v", err)
	}
}

func TestNewSandboxRefusesBroadRoots(t *testing.T) {
	home := t.TempDir()
	fsRoot := filepath.VolumeName(home) + string(filepath.Separator)
	if _, err := NewSandbox(fsRoot, SandboxOptions{Home: home}); err == nil {
		t.Error("filesystem root must be refused")
	}
	if _, err := NewSandbox(home, SandboxOptions{Home: home}); err == nil {
		t.Error("home directory must be refused")
	}
	if _, err := NewSandbox(filepath.Dir(home), SandboxOptions{Home: home}); err == nil {
		t.Error("an ancestor of home must be refused")
	}
	if _, err := NewSandbox(home, SandboxOptions{Home: home, AllowBroadRoot: true}); err != nil {
		t.Errorf("--allow-broad-root should permit it: %v", err)
	}
	project := filepath.Join(home, "project")
	if err := os.Mkdir(project, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := NewSandbox(project, SandboxOptions{Home: home}); err != nil {
		t.Errorf("a project below home is fine: %v", err)
	}
}

func TestSandboxWindowsDeviceNamesWithSpaceBeforeDot(t *testing.T) {
	sb := newTestSandbox(t, true)
	for _, p := range []string{"CON .txt", "NUL .log", "COM1 .x", "sub/lpt1  .a.b", "aux . .z"} {
		if _, err := sb.Resolve(p); err == nil {
			t.Errorf("Resolve(%q) should fail", p)
		}
	}
	if _, err := sb.Resolve("CONSOLE.txt"); err != nil {
		t.Errorf("CONSOLE.txt: %v", err)
	}
}

func TestSandboxUnixAllowsColonsAndBackslashes(t *testing.T) {
	sb := newTestSandbox(t, false)
	sb.win, sb.fold = false, false // the host may be Windows
	for _, p := range []string{"2026-01-01T10:00:00.log", `a\b.txt`, "q?.md", "CON .txt"} {
		if err := sb.checkComponent(p); err != nil {
			t.Errorf("Resolve(%q): %v", p, err)
		}
	}
	for _, p := range []string{"a\x00b", "a\nb", "a\x1bb"} {
		if _, err := sb.Resolve(p); err == nil {
			t.Errorf("Resolve(%q) must fail everywhere", p)
		}
	}
	win := newTestSandbox(t, true)
	for _, p := range []string{"a:b.txt", "a*.txt", "a|b"} {
		if _, err := win.Resolve(p); err == nil {
			t.Errorf("windows Resolve(%q) must fail", p)
		}
	}
}

func TestWithinFolds(t *testing.T) {
	sep := string(filepath.Separator)
	if !within(sep+"Root", sep+"root"+sep+"x", true) || within(sep+"Root", sep+"root"+sep+"x", false) {
		t.Fatal("within fold")
	}
	sb := newTestSandbox(t, true)
	if !sb.fold {
		t.Fatal("windows sandbox must fold case")
	}
}
