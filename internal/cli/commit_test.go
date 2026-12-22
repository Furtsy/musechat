package cli

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

func fakeGit(output string, err error, calls *[][]string) gitFunc {
	return func(args ...string) (string, error) {
		*calls = append(*calls, args)
		return output, err
	}
}

func TestReadDiffRefusesEmpty(t *testing.T) {
	var calls [][]string
	_, err := readDiffSnapshot(fakeGit("  \n", nil, &calls), false)
	if err == nil || !strings.Contains(err.Error(), "nothing to commit") {
		t.Fatalf("err = %v", err)
	}
	if code, _ := classify(err); code != exitUsage {
		t.Fatalf("code = %d", code)
	}
	if strings.Join(calls[0], " ") != "diff --staged" {
		t.Fatalf("args = %v", calls)
	}
}

func TestReadDiffAllUsesHead(t *testing.T) {
	var calls [][]string
	if _, err := readDiffSnapshot(fakeGit("diff --git a b\n", nil, &calls), true); err != nil {
		t.Fatal(err)
	}
	if strings.Join(calls[0], " ") != "diff HEAD" {
		t.Fatalf("args = %v", calls)
	}
}

func TestReadDiffCapsSize(t *testing.T) {
	line := strings.Repeat("+x", 40) + "\n"
	snap, err := readDiffSnapshot(fakeGit(strings.Repeat(line, 2000), nil, new([][]string)), false)
	diff := snap.text
	if err != nil {
		t.Fatal(err)
	}
	if len(diff) > maxCommitDiffBytes+len(diffTruncatedNote) || !strings.HasSuffix(diff, diffTruncatedNote) {
		t.Fatalf("len = %d", len(diff))
	}
	body := strings.TrimSuffix(diff, diffTruncatedNote)
	if last := body[strings.LastIndexByte(body, '\n')+1:]; last != strings.TrimSuffix(line, "\n") {
		t.Fatalf("cut inside a line: %q", last)
	}
}

func TestCleanCommitMessage(t *testing.T) {
	cases := map[string]string{
		"```\nfeat: add export\n```":          "feat: add export",
		"\"fix(cli): handle nil\"":            "fix(cli): handle nil",
		"  feat: x\n\nbody line  \n":          "feat: x\n\nbody line",
		"```text\nchore: bump\n\nmore\n```\n": "chore: bump\n\nmore",
	}
	for in, want := range cases {
		if got := cleanCommitMessage(in); got != want {
			t.Errorf("clean(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFinishCommitPrintsWithoutRunningGit(t *testing.T) {
	var calls [][]string
	var out, errOut bytes.Buffer
	ask := func(prompt string) (string, error) {
		if !strings.Contains(prompt, "Conventional Commits") || strings.Contains(prompt, "hunter2") {
			t.Errorf("prompt = %q", prompt)
		}
		return "feat: add thing", nil
	}
	err := finishCommit(fakeGit("", nil, &calls), ask, "+password=hunter2\n", commitOptions{}, strings.NewReader("y\n"), &out, &errOut)
	if err != nil || out.String() != "feat: add thing\n" || len(calls) != 0 {
		t.Fatalf("out=%q calls=%v err=%v", out.String(), calls, err)
	}
}

func TestFinishCommitApplyAsksFirst(t *testing.T) {
	ask := func(string) (string, error) { return "fix: it", nil }
	for answer, wantCommit := range map[string]bool{"y\n": true, "YES\n": true, "n\n": false, "\n": false, "": false} {
		var calls [][]string
		var out, errOut bytes.Buffer
		err := finishCommit(fakeGit("done\n", nil, &calls), ask, "d", commitOptions{apply: true, all: true}, strings.NewReader(answer), &out, &errOut)
		if err != nil || (len(calls) == 1) != wantCommit {
			t.Errorf("answer %q: calls=%v err=%v", answer, calls, err)
		}
		if wantCommit && strings.Join(calls[0], "|") != "commit|-a|-m|fix: it" {
			t.Errorf("args = %v", calls[0])
		}
	}
}

func TestFinishCommitPropagatesErrors(t *testing.T) {
	boom := errors.New("boom")
	var calls [][]string
	var sink bytes.Buffer
	if err := finishCommit(fakeGit("", nil, &calls), func(string) (string, error) { return "", boom }, "d", commitOptions{}, strings.NewReader(""), &sink, &sink); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if err := finishCommit(fakeGit("", nil, &calls), func(string) (string, error) { return "```\n```", nil }, "d", commitOptions{}, strings.NewReader(""), &sink, &sink); err == nil {
		t.Fatal("empty message accepted")
	}
}

func TestRealGitCommitInTempRepo(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	t.Chdir(dir)
	for _, args := range [][]string{{"init", "-q"}, {"config", "user.email", "t@example.com"}, {"config", "user.name", "T"}, {"config", "commit.gpgsign", "false"}} {
		if out, err := runGit(args...); err != nil {
			t.Skipf("git %v: %v %s", args, err, out)
		}
	}
	if err := os.WriteFile("a.txt", []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readDiffSnapshot(runGit, false); err == nil {
		t.Fatal("empty staged diff accepted")
	}
	if _, err := runGit("add", "a.txt"); err != nil {
		t.Fatal(err)
	}
	snap, err := readDiffSnapshot(runGit, false)
	diff := snap.text
	if err != nil || !strings.Contains(diff, "+hello") {
		t.Fatalf("diff = %q err=%v", diff, err)
	}
	var out, errOut bytes.Buffer
	ask := func(string) (string, error) { return "feat: add a", nil }
	if err := finishCommit(runGit, ask, diff, commitOptions{apply: true}, strings.NewReader("y\n"), &out, &errOut); err != nil {
		t.Fatal(err)
	}
	subject, err := runGit("log", "-1", "--format=%s")
	if err != nil || strings.TrimSpace(subject) != "feat: add a" {
		t.Fatalf("subject = %q err=%v", subject, err)
	}
}

// scriptedGit answers git calls from a table keyed by the joined arguments.
func scriptedGit(answers map[string]string, errs map[string]error, calls *[]string) gitFunc {
	return func(args ...string) (string, error) {
		key := strings.Join(args, " ")
		*calls = append(*calls, key)
		if err := errs[key]; err != nil {
			return "", err
		}
		return answers[key], nil
	}
}

func TestReadDiffAllWithoutHeadCombinesStagedAndUnstaged(t *testing.T) {
	var calls []string
	git := scriptedGit(
		map[string]string{"diff --cached": "diff --git a/new b/new\n+staged\n", "diff": "diff --git a/new b/new\n+unstaged\n"},
		map[string]error{"diff HEAD": errors.New("bad revision 'HEAD'"), "rev-parse --verify --quiet HEAD": errors.New("exit 1")},
		&calls,
	)
	snap, err := readDiffSnapshot(git, true)
	diff := snap.text
	if err != nil || !strings.Contains(diff, "+staged") || !strings.Contains(diff, "+unstaged") {
		t.Fatalf("diff = %q err=%v", diff, err)
	}
	// a failure with an existing HEAD is a real error, not a reason to fall back
	boom := errors.New("index locked")
	calls = nil
	git = scriptedGit(map[string]string{}, map[string]error{"diff HEAD": boom}, &calls)
	if _, err := readDiffSnapshot(git, true); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
}

func TestFinishCommitRefusesWhenDiffChanged(t *testing.T) {
	snapshot, err := readDiffSnapshot(func(...string) (string, error) { return "diff --git a b\n+one\n", nil }, false)
	if err != nil || snapshot.hash == "" {
		t.Fatalf("snapshot %+v err=%v", snapshot, err)
	}
	ask := func(string) (string, error) { return "feat: one", nil }
	for _, tc := range []struct {
		current    string
		wantCommit bool
	}{{"diff --git a b\n+one\n", true}, {"diff --git a b\n+one\n+two\n", false}} {
		var calls []string
		git := func(args ...string) (string, error) {
			calls = append(calls, strings.Join(args, " "))
			if args[0] == "diff" {
				return tc.current, nil
			}
			return "", nil
		}
		var out, errOut bytes.Buffer
		opts := commitOptions{apply: true, diffHash: snapshot.hash}
		err := finishCommit(git, ask, snapshot.text, opts, strings.NewReader("y\n"), &out, &errOut)
		committed := slices.ContainsFunc(calls, func(c string) bool { return strings.HasPrefix(c, "commit") })
		if committed != tc.wantCommit || (err == nil) != tc.wantCommit {
			t.Errorf("current %q: committed=%v err=%v calls=%v", tc.current, committed, err, calls)
		}
	}
}

func TestSnapshotHashCoversTruncatedPart(t *testing.T) {
	line := strings.Repeat("+x", 40) + "\n"
	a, _ := readDiffSnapshot(fakeGit(strings.Repeat(line, 2000), nil, new([][]string)), false)
	b, _ := readDiffSnapshot(fakeGit(strings.Repeat(line, 2000)+"+tail beyond the cut\n", nil, new([][]string)), false)
	if a.text != b.text || a.hash == b.hash {
		t.Fatalf("texts equal=%v hashes equal=%v", a.text == b.text, a.hash == b.hash)
	}
}

func TestEmptyDiffErrorMatchesFlag(t *testing.T) {
	for _, tc := range []struct {
		all  bool
		want string
	}{{false, "no staged changes"}, {true, "no changes to tracked files"}} {
		var calls [][]string
		_, err := readDiffSnapshot(fakeGit("  \n", nil, &calls), tc.all)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("all=%v: error %v, want it to contain %q", tc.all, err, tc.want)
		}
		if tc.all && strings.Contains(err.Error(), "or use --all") {
			t.Fatalf("--all was already passed but the error still suggests it: %v", err)
		}
	}
}
