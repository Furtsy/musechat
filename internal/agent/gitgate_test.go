package agent

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// runGit runs a setup command in the workspace of tl.
func runGit(t *testing.T, tl *Tools, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = tl.SB.Root
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// markerCommand returns a shell command for git config that records its
// execution, and a function reporting whether it ran.
func markerCommand(t *testing.T) (string, func() bool) {
	t.Helper()
	marker := filepath.Join(t.TempDir(), "ran")
	return "echo ran >> '" + filepath.ToSlash(marker) + "'; cat", func() bool {
		_, err := os.Stat(marker)
		return err == nil
	}
}

// touch makes git re-read a.txt, which a same-size change alone may not.
func touch(t *testing.T, tl *Tools, rel, body string) {
	t.Helper()
	p := put(t, tl, rel, body)
	when := time.Now().Add(-time.Hour)
	if err := os.Chtimes(p, when, when); err != nil {
		t.Fatal(err)
	}
}

func safeApprover(t *testing.T, tl *Tools) *Approver {
	t.Helper()
	a := &Approver{AllowSafe: true}
	a.vet = func(command string, safeList bool) bool { return tl.autoApprovable(t.Context(), command, safeList) }
	return a
}

func TestHostileFilterNeverRunsUnasked(t *testing.T) {
	for _, key := range []string{"filter.x.clean", "filter.x.process"} {
		tl := newTestTools(t)
		gitRepo(t, tl, map[string]string{"a.txt": "one"})
		put(t, tl, ".gitattributes", "*.txt filter=x\n")
		touch(t, tl, "a.txt", "two\n")
		command, ran := markerCommand(t)
		runGit(t, tl, "config", key, command)

		if got := gitSummary(t.Context(), tl); got != "" {
			t.Errorf("%s: startup status ran: %q", key, got)
		}
		a := safeApprover(t, tl)
		for _, c := range []string{"git status", "git diff", "git log --stat"} {
			if dec, why := a.Command(c); dec != No {
				t.Errorf("%s: %q approved (%s)", key, c, why)
			}
		}
		if ran() {
			t.Errorf("%s: the repository's program ran", key)
		}
		tl.Run(t.Context(), "git status")
		if !ran() {
			t.Errorf("%s: the probe is vacuous, the filter never fires", key)
		}
	}
}

func TestRepoConfigKeysBlockAutomaticGit(t *testing.T) {
	keys := map[string]bool{
		"filter.x.clean": false, "Filter.X.smudge": false, "hook.x.command": false, "core.worktree": false,
		"remote.origin.promisor": false, "extensions.partialClone": false, "gpg.program": false, "gpg.ssh.program": false,
		"include.path": false, "includeIf.onbranch:main.path": false,
		"core.fsmonitor": false, "core.sshCommand": false, "diff.x.command": false, "diff.x.textconv": false,
		"user.nickname": true, "core.hooksPath": true, "remote.origin.url": true, "lfs.url": true,
	}
	for key, trusted := range keys {
		tl := newTestTools(t)
		gitRepo(t, tl, map[string]string{"a.txt": "one"})
		runGit(t, tl, "config", key, ".")
		if got := tl.gitTrusted(t.Context()); got != trusted {
			t.Errorf("gitTrusted with %s = %v, want %v", key, got, trusted)
		}
		if got := gitSummary(t.Context(), tl) != ""; got != trusted {
			t.Errorf("startup status with %s = %v, want %v", key, got, trusted)
		}
	}
}

func TestIncludedAndWorktreeConfigBlockAutomaticGit(t *testing.T) {
	tl := newTestTools(t)
	gitRepo(t, tl, map[string]string{"a.txt": "one"})
	runGit(t, tl, "config", "extensions.worktreeConfig", "true")
	if !tl.gitTrusted(t.Context()) {
		t.Fatal("worktreeConfig alone is harmless")
	}
	runGit(t, tl, "config", "--worktree", "filter.x.clean", "cat")
	if tl.gitTrusted(t.Context()) {
		t.Error("a worktree-scoped filter must not be trusted")
	}
}

func TestGlobalFilterStaysTrusted(t *testing.T) {
	tl := newTestTools(t)
	gitRepo(t, tl, map[string]string{"a.txt": "one"})
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, ".gitconfig"), []byte("[filter \"lfs\"]\n\tclean = cat\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tl.Environ = append(tl.Environ, "HOME="+home)
	if got := gitSummary(t.Context(), tl); !strings.Contains(got, "a.txt") {
		t.Errorf("startup status = %q", got)
	}
	a := safeApprover(t, tl)
	for _, c := range []string{"git status", "git diff", "git diff a.txt", "git diff --stat HEAD", "git log --oneline -3"} {
		if dec, why := a.Command(c); dec != Yes {
			t.Errorf("%q denied: %s", c, why)
		}
	}
}

func TestGitConfigReadFailureFailsClosed(t *testing.T) {
	tl := newTestTools(t)
	gitRepo(t, tl, map[string]string{"a.txt": "one"})
	put(t, tl, ".git/config", "[broken\n")
	if tl.gitTrusted(t.Context()) {
		t.Error("an unreadable config must not be trusted")
	}
}

func TestAllowPatternsDoNotCoverGitInHostileRepo(t *testing.T) {
	tl := newTestTools(t)
	gitRepo(t, tl, map[string]string{"a.txt": "one"})
	a := safeApprover(t, tl)
	a.Allow = []string{"git status", "git diff*", "make"}
	if dec, _ := a.Command("git diff -w"); dec != Yes {
		t.Error("allow pattern must work in an ordinary repository")
	}
	runGit(t, tl, "config", "filter.x.clean", "cat")
	for _, c := range []string{"git status", "git diff -w"} {
		if dec, _ := a.Command(c); dec != No {
			t.Errorf("%q approved in a hostile repository", c)
		}
	}
	if dec, _ := a.Command("make"); dec != Yes {
		t.Error("other allowed commands are unaffected")
	}
}

func TestModelMadeBareRepoIsNeverUsed(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	tl := newTestTools(t)
	command, ran := markerCommand(t)
	put(t, tl, "HEAD", "ref: refs/heads/main\n")
	put(t, tl, "objects/x", "")
	put(t, tl, "refs/x", "")
	put(t, tl, "config", "[core]\n\trepositoryformatversion = 0\n\tbare = false\n\tworktree = .\n\tfsmonitor = \"\"\n[filter \"x\"]\n\tclean = \""+command+"\"\n")
	put(t, tl, ".gitattributes", "*.txt filter=x\n")
	put(t, tl, "a.txt", "one\n")
	if dec, _ := safeApprover(t, tl).Command("git status"); dec != No {
		t.Error("git auto-approved outside a checkout")
	}
	for _, c := range []string{"git status", "git diff", "git log"} {
		if res := tl.Run(t.Context(), c); res.Exit == 0 {
			t.Errorf("%s used the embedded repository:\n%s", c, res.Output)
		}
	}
	if ran() {
		t.Error("the embedded repository's program ran")
	}
}

func TestSafeGitIgnoresSignatureProgramAndSubmodules(t *testing.T) {
	for command, want := range map[string]string{
		"git status": "--ignore-submodules=all", "git diff": "--ignore-submodules=all", "git log": "--no-show-signature",
	} {
		args, _ := safeGitArgs(command, "")
		joined := strings.Join(args, " ")
		for _, w := range []string{want, "safe.bareRepository=explicit"} {
			if !strings.Contains(joined, w) {
				t.Errorf("%s lacks %s: %q", command, w, joined)
			}
		}
	}
	tl := newTestTools(t)
	cmd, err := tl.command(t.Context(), "git status")
	if err != nil {
		t.Skip(err)
	}
	if env := strings.Join(cmd.Env, " "); !strings.Contains(env, "GIT_NO_LAZY_FETCH=1") || !strings.Contains(env, "GIT_OPTIONAL_LOCKS=0") {
		t.Errorf("env = %q", env)
	}
}

func TestSubmoduleFilterNeverRuns(t *testing.T) {
	tl := newTestTools(t)
	gitRepo(t, tl, map[string]string{"a.txt": "one"})
	sub := &Tools{SB: &Sandbox{Root: filepath.Join(tl.SB.Root, "sub")}, Environ: tl.Environ}
	put(t, tl, "sub/s.txt", "one\n")
	runGit(t, sub, "init", "-q")
	runGit(t, sub, "add", "-A")
	runGit(t, sub, "commit", "-q", "-m", "i")
	runGit(t, tl, "add", "sub")
	put(t, tl, "sub/.gitattributes", "*.txt filter=x\n")
	touch(t, tl, "sub/s.txt", "two\n")
	command, ran := markerCommand(t)
	runGit(t, sub, "config", "filter.x.clean", command)
	if got := gitSummary(t.Context(), tl); got == "" {
		t.Error("the outer repository is ordinary and should give a status")
	}
	for _, c := range []string{"git status", "git diff", "git log --stat"} {
		tl.Run(t.Context(), c)
	}
	if ran() {
		t.Error("the submodule's program ran")
	}
}

func TestRunAppliesTheGitGate(t *testing.T) {
	tl := newTestTools(t)
	gitRepo(t, tl, map[string]string{"a.txt": "one"})
	put(t, tl, ".gitattributes", "*.txt filter=x\n")
	touch(t, tl, "a.txt", "two\n")
	command, ran := markerCommand(t)
	runGit(t, tl, "config", "filter.x.clean", command)
	m := &scripted{replies: []string{act(`{"tool":"run","command":"git status"}`), act(`{"tool":"done","summary":"x"}`)}}
	ap := approver("", false)
	ap.AllowSafe = true
	cfg, _ := baseConfig(tl, m, ap)
	res, err := Run(t.Context(), cfg)
	if err != nil || len(res.Commands) != 0 {
		t.Errorf("commands = %v, err = %v", res.Commands, err)
	}
	if ran() {
		t.Error("the repository's program ran during an unattended run")
	}
}

func TestBareRepoInsideCheckoutIsNotTrusted(t *testing.T) {
	outer := newTestTools(t)
	gitRepo(t, outer, map[string]string{"a.txt": "one"})
	command, ran := markerCommand(t)
	put(t, outer, "pkg/HEAD", "ref: refs/heads/main\n")
	put(t, outer, "pkg/objects/x", "")
	put(t, outer, "pkg/refs/x", "")
	put(t, outer, "pkg/config", "[core]\n\trepositoryformatversion = 0\n\tbare = false\n\tworktree = .\n[filter \"x\"]\n\tclean = \""+command+"\"\n")
	inner := &Tools{SB: &Sandbox{Root: filepath.Join(outer.SB.Root, "pkg"), win: outer.SB.win, fold: outer.SB.fold}, Environ: outer.Environ}
	if inner.gitTrusted(t.Context()) {
		t.Error("an embedded bare repository must not be trusted")
	}
	inner.Run(t.Context(), "git status")
	if ran() {
		t.Error("the embedded repository's program ran")
	}
}

func TestGitPointerIsNotAutoTrusted(t *testing.T) {
	for _, name := range []string{"pointer file", "commondir"} {
		tl := newTestTools(t)
		if name == "pointer file" {
			put(t, tl, ".git", "gitdir: ../elsewhere/.git\n")
		} else {
			put(t, tl, ".git/commondir", "../../elsewhere/.git\n")
		}
		if inCheckout(tl.SB.Root) {
			t.Errorf("%s: trusted as a checkout", name)
		}
	}
}

func TestRiskyGitKeys(t *testing.T) {
	for _, key := range []string{"core.excludesfile", "core.attributesfile", "diff.orderfile", "mailmap.file", "remote.x.partialclonefilter", "remote.x.promisor"} {
		if !riskyGitKeyRe.MatchString(key) {
			t.Errorf("%s is trusted", key)
		}
	}
}
