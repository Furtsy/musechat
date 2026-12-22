package agent

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestScrubEnvDropsRelativePathEntries(t *testing.T) {
	get := func(env []string) (string, bool) {
		for _, kv := range env {
			if v, ok := strings.CutPrefix(kv, "PATH="); ok {
				return v, true
			}
		}
		return "", false
	}
	for _, in := range []string{":.:rel:/usr/bin::/bin:", ".:/usr/bin:./bin:/bin:bin"} {
		got, _ := get(scrubEnv([]string{"PATH=" + in}, "linux"))
		if got != "/usr/bin:/bin" {
			t.Errorf("PATH %q became %q", in, got)
		}
	}
	for _, goos := range []string{"linux", "darwin", "freebsd"} {
		if v, ok := get(scrubEnv([]string{"PATH=:.:rel"}, goos)); ok {
			t.Errorf("%s: an all-relative PATH must be removed, got %q", goos, v)
		}
	}
	if v, _ := get(scrubEnv([]string{`PATH=C:\a;.;b`}, "windows")); v != `C:\a;.;b` {
		t.Errorf("windows PATH must be untouched, got %q", v)
	}
}

func TestCommandEnvIsNonInteractive(t *testing.T) {
	in := []string{"PATH=/bin:.", "SSH_ASKPASS=/x", "GIT_ASKPASS=/y", "GIT_TERMINAL_PROMPT=1", "HOME=/h"}
	got := strings.Join(commandEnv(in, "linux"), "\n")
	for _, want := range []string{"PATH=/bin", "GIT_TERMINAL_PROMPT=0", "GIT_SSH_COMMAND=ssh -oBatchMode=yes", "HOME=/h", "NoDefaultCurrentDirectoryInExePath=1"} {
		if !strings.Contains(got, want+"\n") && !strings.HasSuffix(got, want) {
			t.Errorf("missing %q in %q", want, got)
		}
	}
	for _, bad := range []string{"SSH_ASKPASS", "GIT_ASKPASS", "GIT_TERMINAL_PROMPT=1", "PATH=/bin:."} {
		if strings.Contains(got, bad) {
			t.Errorf("%q must be gone from %q", bad, got)
		}
	}
	keep := commandEnv([]string{"GIT_SSH_COMMAND=ssh -i mine"}, "linux")
	if n := strings.Count(strings.Join(keep, "\n"), "GIT_SSH_COMMAND="); n != 1 || !strings.Contains(strings.Join(keep, "\n"), "ssh -i mine") {
		t.Errorf("a user's GIT_SSH_COMMAND must win: %v", keep)
	}
}

func TestSafeListArgs(t *testing.T) {
	if name, args, ok := safeListArgs("ls -la internal", "linux"); !ok || name != "ls" || strings.Join(args, " ") != "-la internal" {
		t.Errorf("ls: %q %v %v", name, args, ok)
	}
	if name, _, ok := safeListArgs("dir sub", "freebsd"); !ok || name != "dir" {
		t.Errorf("dir on a unix: %q %v", name, ok)
	}
	for _, c := range []struct{ cmd, goos string }{{"ls", "windows"}, {"dir", "windows"}, {"ls ..", "linux"}, {"ls; id", "linux"}, {"git status", "linux"}, {"ls $HOME", "darwin"}} {
		if _, _, ok := safeListArgs(c.cmd, c.goos); ok {
			t.Errorf("safeListArgs(%q, %s) must be false", c.cmd, c.goos)
		}
	}
}

func TestEnvLine(t *testing.T) {
	cases := []struct {
		goos, shell string
		want        []string
	}{
		{"linux", "/bin/sh", []string{"os: linux/amd64", "shell: /bin/sh", "dash", "no [[ ]]", "echo -e"}},
		{"darwin", "/bin/sh", []string{"os: darwin/amd64", "sed -i needs an argument", "no grep -P", "no date -d"}},
		{"windows", `C:\Windows\System32\cmd.exe`, []string{"os: windows/amd64", "cmd.exe"}},
		{"freebsd", "", []string{"os: freebsd/amd64", "shell: unknown", "POSIX"}},
	}
	for _, c := range cases {
		got := envLine(c.goos, "amd64", c.shell)
		for _, w := range c.want {
			if !strings.Contains(got, w) {
				t.Errorf("envLine(%s) = %q, missing %q", c.goos, got, w)
			}
		}
		if len(got) > 200 {
			t.Errorf("envLine(%s) is %d bytes; keep it short", c.goos, len(got))
		}
	}
}

func TestFirstMessageTellsOSAndShell(t *testing.T) {
	tl := newTestTools(t)
	msg := FirstMessage(t.Context(), "do it", tl)
	if !strings.Contains(msg, "ENVIRONMENT") || !strings.Contains(msg, "os: ") || !strings.Contains(msg, "shell: ") {
		t.Fatalf("no environment line:\n%s", msg)
	}
	if strings.Index(msg, "ENVIRONMENT") > strings.Index(msg, "TASK:") {
		t.Error("environment must come before the task")
	}
}

func TestOwnerMismatchMessage(t *testing.T) {
	msg := ownerMismatch("/home/u/.local/state/musechat", 0, 1000).Error()
	for _, w := range []string{"owned by uid 0, expected 1000", "sudo chown -R $USER /home/u/.local/state/musechat", "sudo", "container"} {
		if !strings.Contains(msg, w) {
			t.Errorf("%q missing from %q", w, msg)
		}
	}
}

func TestTimeoutHintText(t *testing.T) {
	if !strings.Contains(timeoutHint, "may have been waiting for input") || !strings.Contains(timeoutHint, "commands cannot prompt") {
		t.Fatal(timeoutHint)
	}
}

func foldSandbox(same func(a, b string) (bool, error)) *Sandbox {
	sep := string(filepath.Separator)
	return &Sandbox{Root: sep + filepath.Join("Users", "Me", "Proj"), fold: true, verifyFold: true, same: same}
}

func TestContainsFoldNeedsSameFile(t *testing.T) {
	sep := string(filepath.Separator)
	folded := sep + filepath.Join("users", "me", "proj", "a.txt")
	exact := sep + filepath.Join("Users", "Me", "Proj", "a.txt")

	calls := 0
	sb := foldSandbox(func(a, b string) (bool, error) { calls++; return true, nil })
	if !sb.contains(sb.Root, exact, false) || calls != 0 {
		t.Errorf("an exact match must not need SameFile (calls=%d)", calls)
	}
	if !sb.contains(sb.Root, folded, false) || calls != 1 {
		t.Errorf("same file: folded match must count (calls=%d)", calls)
	}

	var gotA string
	sb = foldSandbox(func(a, b string) (bool, error) { gotA = a; return false, nil })
	if sb.contains(sb.Root, folded, false) {
		t.Error("case-sensitive volume: a folded-only match must be rejected")
	}
	if gotA != sep+filepath.Join("users", "me", "proj") {
		t.Errorf("SameFile was asked about %q", gotA)
	}

	sb = foldSandbox(func(a, b string) (bool, error) { return false, errors.New("stat failed") })
	if sb.contains(sb.Root, folded, false) {
		t.Error("unknown with fail-closed=false must reject")
	}
	if !sb.contains(sb.Root, folded, true) {
		t.Error("unknown with fail-closed=true must match")
	}
	if sb.contains(sb.Root, sep+filepath.Join("users", "me", "other"), true) {
		t.Error("a different directory never matches")
	}
}

func TestProtectedFoldFailsClosed(t *testing.T) {
	sep := string(filepath.Separator)
	state := sep + filepath.Join("Users", "Me", "State")
	sb := foldSandbox(func(a, b string) (bool, error) { return false, errors.New("gone") })
	sb.protected = []string{state}
	if !sb.isProtected(sep + filepath.Join("users", "me", "state", "consent")) {
		t.Error("unknown folded match against the state dir must count as protected")
	}
	sb.same = func(a, b string) (bool, error) { return false, nil }
	if sb.isProtected(sep + filepath.Join("users", "me", "state", "consent")) {
		t.Error("a different directory on a case-sensitive volume is not protected")
	}
	sb.same = func(a, b string) (bool, error) { return true, nil }
	if !sb.isProtected(sep + filepath.Join("users", "me", "state", "consent")) {
		t.Error("same directory must be protected")
	}
}

func TestAbsPathThroughSymlinkedRootInjected(t *testing.T) {
	sep := string(filepath.Separator)
	root := sep + filepath.Join("private", "tmp", "x")
	link := sep + "tmp"
	sb := &Sandbox{Root: root}
	sb.resolve = func(abs string) (string, error) {
		if abs == link || strings.HasPrefix(abs, link+sep) {
			return sep + filepath.Join("private", "tmp") + strings.TrimPrefix(abs, link), nil
		}
		return abs, nil
	}
	rel, err := sb.absToRel(filepath.Join(link, "x", "f.txt"))
	if err != nil || rel != "f.txt" {
		t.Fatalf("rel=%q err=%v", rel, err)
	}
	if rel, err = sb.absToRel(filepath.Join(link, "x")); err != nil || rel != "." {
		t.Fatalf("the root itself: rel=%q err=%v", rel, err)
	}
	for _, out := range []string{filepath.Join(link, "other", "f"), filepath.Join(link, "x-sibling"), sep + filepath.Join("etc", "passwd")} {
		if _, err := sb.absToRel(out); err == nil {
			t.Errorf("%s must be rejected", out)
		}
	}
	sb.resolve = func(string) (string, error) { return "", errors.New("dangling") }
	if _, err := sb.absToRel(filepath.Join(link, "x", "f")); err == nil {
		t.Error("an unresolvable path must be rejected")
	}
}

func TestAbsPathThroughSymlinkedRootReal(t *testing.T) {
	realDir := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(realDir, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	sb, err := NewSandbox(link, SandboxOptions{Home: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sb.Resolve(filepath.Join(link, "f.txt")); err != nil {
		t.Errorf("absolute path through the symlinked root: %v", err)
	}
	if _, err := sb.Resolve(link); err != nil {
		t.Errorf("the symlinked root itself: %v", err)
	}
	if _, err := sb.Resolve(filepath.Join(t.TempDir(), "f.txt")); err == nil {
		t.Error("an unrelated absolute path must still be rejected")
	}
}
