package cli

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"github.com/Furtsy/musechat/internal/chat"
	"github.com/Furtsy/musechat/internal/hatch"
	"github.com/Furtsy/musechat/internal/state"
	"github.com/Furtsy/musechat/internal/textutil"
)

// maxCommitDiffBytes caps the diff sent to Muse; a longer diff is cut at a
// line boundary and marked as truncated.
const maxCommitDiffBytes = 32 * 1024

const diffTruncatedNote = "\n[diff truncated]\n"

// gitFunc runs git with args in the current directory and returns its stdout.
type gitFunc func(args ...string) (string, error)

func runGit(args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return string(out), fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return string(out), nil
}

type commitOptions struct {
	apply, all  bool
	interactive bool
	// diffHash is the hash of the diff the message was written for; when set,
	// finishCommit refuses to commit if the diff changed meanwhile.
	diffHash string
}

func commitCommand(st *state.State, f flags, log func(string, string)) error {
	opts := commitOptions{apply: f.has("apply"), all: f.has("all"), interactive: isTTY(os.Stdin)}
	snapshot, err := readDiffSnapshot(runGit, opts.all)
	if err != nil {
		return err
	}
	diff := snapshot.text
	opts.diffHash = snapshot.hash
	if opts.apply && !opts.interactive {
		return usagef("--apply asks for confirmation and needs an interactive terminal; run `musechat commit` and commit yourself")
	}
	return withConnection(st, f, log, func(_ *hatch.Client, service *chat.Service) error {
		return finishCommit(runGit, sideAsk(st, service), diff, opts, os.Stdin, os.Stdout, os.Stderr)
	})
}

// diffSnapshot is the diff to describe plus a hash of the full, untruncated
// diff it came from.
type diffSnapshot struct {
	text string
	hash string
}

// rawDiff returns what the commit would contain: the staged diff, or with all
// the tracked changes against HEAD. Before the first commit there is no HEAD, so
// the staged and unstaged diffs are combined.
func rawDiff(git gitFunc, all bool) (string, error) {
	if !all {
		return git("diff", "--staged")
	}
	diff, err := git("diff", "HEAD")
	if err == nil {
		return diff, nil
	}
	if _, headErr := git("rev-parse", "--verify", "--quiet", "HEAD"); headErr == nil {
		return "", err // HEAD exists: a real failure
	}
	staged, err := git("diff", "--cached")
	if err != nil {
		return "", err
	}
	unstaged, err := git("diff")
	if err != nil {
		return "", err
	}
	return staged + unstaged, nil
}

func hashDiff(diff string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(diff)))
	return hex.EncodeToString(sum[:])
}

// readDiffSnapshot reads the diff once. An empty diff is an error; an oversized
// one is truncated in text but hashed whole.
func readDiffSnapshot(git gitFunc, all bool) (diffSnapshot, error) {
	raw, err := rawDiff(git, all)
	if err != nil {
		return diffSnapshot{}, err
	}
	diff := strings.TrimSpace(raw)
	if diff == "" {
		if all {
			return diffSnapshot{}, usagef("nothing to commit: no changes to tracked files")
		}
		return diffSnapshot{}, usagef("nothing to commit: no staged changes (stage with `git add`, or use --all)")
	}
	snapshot := diffSnapshot{hash: hashDiff(diff)}
	if len(diff) > maxCommitDiffBytes {
		diff = diff[:maxCommitDiffBytes]
		if cut := strings.LastIndexByte(diff, '\n'); cut > 0 {
			diff = diff[:cut]
		}
		diff += diffTruncatedNote
	}
	snapshot.text = strings.ToValidUTF8(diff, "")
	return snapshot, nil
}

func commitPrompt(diff string) string {
	return "Write a Conventional Commits message for this diff: `type(scope): subject` with the subject under 72 characters, " +
		"then an optional short body. Reply with only the commit message, no code fences or commentary.\n\n" +
		textutil.Redact(diff)
}

// cleanCommitMessage strips code fences and wrapping quotes models like to add.
func cleanCommitMessage(reply string) string {
	var kept []string
	for _, line := range strings.Split(strings.TrimSpace(textutil.Safe(reply)), "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "```") {
			kept = append(kept, strings.TrimRight(line, " \t"))
		}
	}
	message := strings.TrimSpace(strings.Join(kept, "\n"))
	if len(message) > 1 && message[0] == '"' && message[len(message)-1] == '"' {
		message = message[1 : len(message)-1]
	}
	return strings.TrimSpace(message)
}

// finishCommit asks Muse for a message, prints it and, only with --apply and a
// yes from the user, runs `git commit`. It never pushes.
func finishCommit(git gitFunc, ask askFunc, diff string, opts commitOptions, in io.Reader, out, errOut io.Writer) error {
	reply, err := ask(commitPrompt(diff))
	if err != nil {
		return err
	}
	message := cleanCommitMessage(reply)
	if message == "" {
		return errors.New("Muse returned an empty commit message") //nolint:staticcheck // Muse is a product name
	}
	_, _ = fmt.Fprintln(out, message)
	if !opts.apply {
		return nil
	}
	_, _ = fmt.Fprint(errOut, "Commit with this message? [y/N] ")
	answer, _ := bufio.NewReader(in).ReadString('\n')
	if answer = strings.ToLower(strings.TrimSpace(answer)); answer != "y" && answer != "yes" {
		_, _ = fmt.Fprintln(errOut, "Not committed.")
		return nil
	}
	if opts.diffHash != "" {
		current, err := rawDiff(git, opts.all)
		if err != nil {
			return err
		}
		if hashDiff(current) != opts.diffHash {
			return errors.New("the changes to commit changed while the message was written; nothing was committed (run musechat commit again)")
		}
	}
	args := []string{"commit", "-m", message}
	if opts.all {
		args = []string{"commit", "-a", "-m", message}
	}
	result, err := git(args...)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprint(errOut, result)
	return nil
}
