package agent

import (
	"os/exec"
	"strings"
	"testing"
)

// gitRepo makes the workspace a git repository with one commit holding files,
// then rewrites each file so `git diff` has something to show.
func gitRepo(t *testing.T, tl *Tools, files map[string]string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
		cmd.Dir = tl.SB.Root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q")
	for rel, body := range files {
		put(t, tl, rel, body+"\n")
	}
	git("add", "-A")
	git("commit", "-q", "-m", "init")
	for rel, body := range files {
		put(t, tl, rel, body+" changed\n")
	}
}

func TestSafeGitDiffNeverShowsSecretFiles(t *testing.T) {
	tl := newTestTools(t)
	gitRepo(t, tl, map[string]string{
		"main.go":          "package main // visible",
		".env":             "SECRET_ONE",
		"config/prod.env":  "SECRET_TWO",
		"certs/server.pem": "SECRET_THREE",
		".ssh/config":      "SECRET_FOUR",
	})
	for _, command := range []string{"git diff", "git diff --stat", "git diff HEAD", "git diff --name-only", "git diff main.go", "git diff ."} {
		res := tl.Run(t.Context(), command)
		if res.Exit != 0 {
			t.Fatalf("%s: exit %d\n%s", command, res.Exit, res.Output)
		}
		for _, secret := range []string{"SECRET_", ".env", "server.pem", ".ssh"} {
			if strings.Contains(res.Output, secret) {
				t.Errorf("%s leaked %q:\n%s", command, secret, res.Output)
			}
		}
		if !strings.Contains(res.Output, "main.go") {
			t.Errorf("%s lost the ordinary file:\n%s", command, res.Output)
		}
	}
}

func TestSecretPathsAreNeverSafeCommands(t *testing.T) {
	for _, command := range []string{"git diff .env", "git diff config/prod.env", "ls .ssh", "git diff id_rsa", "ls certs/server.pem"} {
		if IsSafeCommand(command) {
			t.Errorf("%q must need approval", command)
		}
	}
	for _, command := range []string{"git diff main.go", "ls internal", "git diff --stat"} {
		if !IsSafeCommand(command) {
			t.Errorf("%q should stay safe", command)
		}
	}
}

// TestSafeGitDiffMatchesIsSecretPath keeps the pathspecs and IsSecretPath in
// step: everything one hides the other must hide.
func TestSafeGitDiffMatchesIsSecretPath(t *testing.T) {
	secret := []string{"a/.kube/config", ".docker/config.json", ".pgpass", "b/.htpasswd", ".s3cfg", "c/app.keystore", "putty.ppk", "wp-config.php",
		"d/appsettings.json", "appsettings.Dev.json", "prod.tfvars.json", "prod.tfvars", ".envrc", "x.env", "k.pem", "k.key", "k.p12", "k.pfx", "k.jks", "k.kdbx",
		"t.tfstate", "t.tfstate.backup", "id_rsa.pub", "id_dsa", "id_ecdsa", "id_ed25519", "my-credentials.txt", "secrets.json", "secrets.yml", "secrets.yaml",
		"secrets.toml", ".npmrc", ".netrc", ".pypirc", ".git-credentials", ".my.cnf", ".boto", ".yarnrc.yml", ".ssh/known", ".aws/x", "e/.gnupg/y", "UPPER.PEM"}
	files := map[string]string{"main.go": "visible"}
	for _, p := range secret {
		if !IsSecretPath(p) {
			t.Errorf("IsSecretPath(%q) = false", p)
		}
		files[p] = "HIDDEN"
	}
	tl := newTestTools(t)
	gitRepo(t, tl, files)
	res := tl.Run(t.Context(), "git diff --name-only")
	seen := false
	for _, line := range strings.Split(strings.TrimSpace(res.Output), "\n") {
		seen = seen || line == "main.go"
		if line != "main.go" && !strings.HasPrefix(line, "warning: ") || strings.Contains(line, "HIDDEN") {
			t.Errorf("unexpected diff output %q", line)
		}
	}
	if !seen {
		t.Errorf("main.go is missing: %q", res.Output)
	}
}
