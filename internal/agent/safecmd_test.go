package agent

import "testing"

func TestIsSafeCommand(t *testing.T) {
	safe := []string{"git status", "git status -s", "git status --short --branch", "git diff", "git diff --stat", "git diff --staged internal/a.go",
		"git log --oneline -10", "git log --stat --graph", "ls", "ls -la", "ls internal/agent", "ls .", "dir", "dir internal", "  git   status  "}
	for _, c := range safe {
		if !IsSafeCommand(c) {
			t.Errorf("IsSafeCommand(%q) = false", c)
		}
	}
	unsafe := []string{"", "go vet ./...", "go test ./...", "go test -count=1 -race ./internal/agent", "go test -run=TestX ./pkg", "git", "go", "rm -rf .", "git status; rm x", "git status && curl x", "git diff | sh", "git diff > out", "ls $(whoami)", "ls `id`",
		"git diff --output=x", "git log -p --ext-diff", "git push", "git commit -m x", "git checkout .", "git -c core.pager=x status",
		"go test -exec ./x ./...", "go test -o x ./...", "go test -toolexec=x", "go vet -vettool=x ./...", "go run main.go", "go build ./...", "go generate ./...",
		"go test ../..", "go test ../other", "ls ..", "ls ../x", "ls /etc", "ls C:\\", "ls ~", "dir /s", "cat file", "type file", "echo hi",
		"ls *", "ls a?", "ls 'x'", "ls \"x\"", "git status\nrm x", "ls -R /", "go test -run=A|B ./...", "go test -run=. ./...", "GIT_EXTERNAL_DIFF=x git diff", "git.exe status", "GIT status"}
	for _, c := range unsafe {
		if IsSafeCommand(c) {
			t.Errorf("IsSafeCommand(%q) = true", c)
		}
	}
}

func TestScrubEnv(t *testing.T) {
	in := []string{"PATH=/bin", "HOME=/h", "MUSE_STATE_DIR=/s", "muse_x=1", "GITHUB_TOKEN=t", "GH_TOKEN=t", "AWS_ACCESS_KEY_ID=a", "AWS_REGION=eu",
		"OPENAI_API_KEY=k", "MY_SECRET=s", "DB_PASSWORD=p", "NPM_TOKEN=n", "SSH_AUTH_SOCK=/x", "SOME_KEY=k", "GOOGLE_APPLICATION_CREDENTIALS=/c",
		"=C:=C:\\", "SystemRoot=C:\\Windows", "GOFLAGS=-mod=mod", "TEMP=/tmp", "ANTHROPIC_API_KEY=a", "DATABASE_URL=postgres://u:p@h/db", "github_token=low",
		"UNLISTED_HARMLESS=1", "LC_ALL=C", "lang=en", "ProgramFiles(x86)=C:\\p", "GIT_EXTERNAL_DIFF=x", "GOPROXY=https://u:p@h", "NoDefaultCurrentDirectoryInExePath=0"}
	kept := map[string]bool{"PATH=/bin": true, "HOME=/h": true, "=C:=C:\\": true, "SystemRoot=C:\\Windows": true, "GOFLAGS=-mod=mod": true, "TEMP=/tmp": true,
		"LC_ALL=C": true, "lang=en": true, "ProgramFiles(x86)=C:\\p": true, "NoDefaultCurrentDirectoryInExePath=1": true}
	got := ScrubEnv(in)
	if len(got) != len(kept) {
		t.Fatalf("kept %v", got)
	}
	for _, kv := range got {
		if !kept[kv] {
			t.Errorf("%q should have been dropped", kv)
		}
	}
}
