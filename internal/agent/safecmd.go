package agent

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
)

// shellMeta rejects anything a shell could expand, chain or redirect.
const shellMeta = ";&|<>$`()[]{}*?!^%\"'\\~#\n\r\x00"

var (
	pathArgRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_./-]*$`)
	logNumRe  = regexp.MustCompile(`^-[0-9]{1,3}$`)
)

type safeSpec struct {
	flags map[string]bool
	// args validates non-flag arguments.
	args func(string) bool
	// regexFlags validates flags that carry a value.
	regexFlags []*regexp.Regexp
}

func set(items ...string) map[string]bool {
	m := map[string]bool{}
	for _, i := range items {
		m[i] = true
	}
	return m
}

// relPathOK accepts a plain relative path inside the workspace. A path that
// names a credential file is never "safe": running a command on it must be
// approved by hand, like reading the file.
func relPathOK(a string) bool {
	return a == "." || pathArgRe.MatchString(a) && !hasDotDot(a) && !IsSecretPath(a)
}

func hasDotDot(a string) bool {
	for _, part := range strings.Split(a, "/") {
		if part == ".." {
			return true
		}
	}
	return false
}

// safeCommands is deliberately tiny and read-only. go test and go vet are not
// on it: they compile and run code from the workspace.
var safeCommands = map[string]safeSpec{
	"git status": {flags: set("-s", "--short", "-b", "--branch", "--porcelain"), args: func(string) bool { return false }},
	"git diff":   {flags: set("--stat", "--staged", "--cached", "--name-only", "--name-status", "-w"), args: relPathOK},
	"git log":    {flags: set("--oneline", "--stat", "--graph", "--decorate", "--no-color"), args: func(string) bool { return false }, regexFlags: []*regexp.Regexp{logNumRe}},
	"ls":         {flags: set("-l", "-a", "-la", "-al", "-1", "-h", "-lh"), args: relPathOK},
	"dir":        {args: relPathOK},
}

// IsSafeCommand reports whether command is on the read-only allowlist. Any
// shell metacharacter rejects it, as does any flag or argument not listed.
func IsSafeCommand(command string) bool {
	if strings.ContainsAny(command, shellMeta) {
		return false
	}
	fields := strings.Fields(command)
	if len(fields) == 0 {
		return false
	}
	name, rest := fields[0], fields[1:]
	if name == "git" || name == "go" {
		if len(rest) == 0 {
			return false
		}
		name, rest = name+" "+rest[0], rest[1:]
	}
	spec, ok := safeCommands[name]
	if !ok {
		return false
	}
	for _, arg := range rest {
		if !spec.accepts(arg) {
			return false
		}
	}
	return true
}

func (s safeSpec) accepts(arg string) bool {
	if !strings.HasPrefix(arg, "-") {
		return s.args != nil && s.args(arg)
	}
	if s.flags[arg] {
		return true
	}
	for _, re := range s.regexFlags {
		if re.MatchString(arg) {
			return true
		}
	}
	return false
}

// safeGitArgs returns the hardened argument list when command is an
// allowlisted git command, so it can run without a shell. root is the
// workspace the command runs in.
func safeGitArgs(command, root string) ([]string, bool) {
	if !IsSafeCommand(command) {
		return nil, false
	}
	fields := strings.Fields(command)
	if fields[0] != "git" {
		return nil, false
	}
	args := hardenedGitArgs(fields[1], fields[2:])
	if fields[1] == "diff" {
		args = withSecretExcludes(args, len(args)-len(fields[2:]), root)
	}
	return args, true
}

// secretPathspecs keep credential files out of a diff even when the user runs
// a bare `git diff`. They are built from the tables behind IsSecretPath, plus
// every secrets.* file; output is redacted as well.
var secretPathspecs = func() []string {
	const exclude = ":(exclude,glob,icase)**/"
	specs := []string{exclude + "secrets.*"}
	for _, glob := range secretNames {
		specs = append(specs, exclude+glob)
	}
	for _, dir := range secretDirs {
		specs = append(specs, exclude+dir+"**")
	}
	return specs
}()

// withSecretExcludes rewrites the user part of a git diff (args[userStart:])
// into "<flags and revisions> -- <paths or .> <secret excludes>". Git itself
// decides between a revision and a path by whether the path exists, so a
// positional argument that exists in the workspace is a path and anything else
// is a revision; this keeps `git diff`, `git diff HEAD~1` and
// `git diff a.go` meaning what they meant.
func withSecretExcludes(args []string, userStart int, root string) []string {
	out := append([]string(nil), args[:userStart]...)
	var paths []string
	for _, arg := range args[userStart:] {
		if !strings.HasPrefix(arg, "-") && root != "" {
			if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(arg))); err == nil {
				paths = append(paths, arg)
				continue
			}
		}
		out = append(out, arg)
	}
	if len(paths) == 0 {
		paths = []string{"."}
	}
	out = append(out, "--")
	out = append(out, paths...)
	return append(out, secretPathspecs...)
}

// safeListArgs returns the program and arguments when command is an
// allowlisted ls or dir on a system where it is a real program (not cmd.exe's
// built-in dir), so it can run without a shell.
func safeListArgs(command, goos string) (string, []string, bool) {
	if goos == "windows" || !IsSafeCommand(command) {
		return "", nil, false
	}
	fields := strings.Fields(command)
	if fields[0] != "ls" && fields[0] != "dir" {
		return "", nil, false
	}
	return fields[0], fields[1:], true
}

// hardenedGit precedes every git subcommand the agent runs directly. It
// switches off the pager, fsmonitor, external diff and hook scripts, and ignores
// a repository that is not marked by a .git entry.
var hardenedGit = []string{"--no-pager", "-c", "core.fsmonitor=false", "-c", "diff.external=", "-c", "core.hooksPath=" + os.DevNull, "-c", "safe.bareRepository=explicit"}

// directGitEnv stops directly run git from fetching missing objects, which can
// start a program named by the repository, and from writing to it.
var directGitEnv = []string{"GIT_NO_LAZY_FETCH=1", "GIT_OPTIONAL_LOCKS=0"}

// hardenedGitArgs adds the per-subcommand switches: submodules carry their own
// config, and diff and log can start diff drivers or a signature checker.
// Programs that only the repository config can name, such as filters, have no
// switch; gitTrusted looks for those.
func hardenedGitArgs(sub string, rest []string) []string {
	args := append(slices.Clone(hardenedGit), sub, "--ignore-submodules=all")
	if sub == "log" {
		args = append(args, "--no-show-signature")
	}
	if sub == "diff" || sub == "log" {
		args = append(args, "--no-ext-diff", "--no-textconv")
	}
	return append(args, rest...)
}

var (
	// riskyGitKeyRe matches config keys that can make git run a program or work
	// outside the checkout.
	riskyGitKeyRe = regexp.MustCompile(`(?is)^(filter\..*|hook\..*|gpg\..*|include\..*|includeif\..*|core\.(worktree|excludesfile|attributesfile|fsmonitor|sshcommand)|diff\.orderfile|diff\..*\.(command|textconv)|mailmap\.file|remote\..*\.(promisor|partialclonefilter)|extensions\.partialclone)$`)
	gitWordRe     = regexp.MustCompile(`(?i)\bgit\b`)
)

// isGitInvocation reports whether command names the git program, including
// git.exe on Windows. It is used to hold git commands matched by an
// allow_commands prefix to the safe-command argument rules.
func isGitInvocation(command string) bool {
	fields := strings.Fields(command)
	if len(fields) == 0 {
		return false
	}
	return strings.TrimSuffix(strings.ToLower(fields[0]), ".exe") == "git"
}

// gitPrefixAllowed reports whether a command matched by an allow_commands
// prefix may run unasked. Git commands must also pass IsSafeCommand, so a
// pattern such as "git diff*" cannot auto-approve --no-index, --ext-diff,
// --textconv, -c, --exec-path or shell metacharacters; those still need an
// explicit interactive answer. Commands that pass take the hardened direct
// git path in Tools.command instead of an unhardened shell.
func gitPrefixAllowed(command string) bool {
	if !isGitInvocation(command) {
		return true
	}
	return IsSafeCommand(command)
}

// autoApprovable reports whether command may run without asking in this
// workspace. A command that mentions git needs a trusted repository; one from
// the safe list (safeList) must also stay inside the workspace.
func (t *Tools) autoApprovable(ctx context.Context, command string, safeList bool) bool {
	if gitWordRe.MatchString(command) && !t.gitTrusted(ctx) {
		return false
	}
	return !safeList || t.staysInside(ctx, strings.Fields(command))
}

// gitTrusted reports whether the workspace lies in a checkout whose own config
// names no program for git to run. System and global config belong to the user
// and are trusted. Any doubt counts as no.
func (t *Tools) gitTrusted(ctx context.Context) bool {
	if !inCheckout(t.SB.Root) {
		return false
	}
	out, err := t.gitOutput(ctx, append(slices.Clone(hardenedGit), "config", "--no-includes", "--show-scope", "--name-only", "-z", "--list"))
	if err != nil {
		return false
	}
	fields := strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
	if len(fields)%2 != 0 {
		return false
	}
	sawRepo := false
	for i := 0; i < len(fields); i += 2 {
		switch fields[i] {
		case "system", "global", "command":
			continue
		}
		sawRepo = true
		if riskyGitKeyRe.MatchString(fields[i+1]) {
			return false
		}
	}
	return sawRepo
}

// inCheckout reports whether the nearest .git of dir is a plain directory. A
// pointer file, link or commondir can name a repository outside the workspace.
func inCheckout(dir string) bool {
	for {
		p := filepath.Join(dir, ".git")
		if info, err := os.Lstat(p); err == nil {
			if !info.IsDir() {
				return false
			}
			_, err := os.Lstat(filepath.Join(p, "commondir"))
			return os.IsNotExist(err)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}
		dir = parent
	}
}

// gitOutput runs git directly in the workspace and returns its raw output.
func (t *Tools) gitOutput(ctx context.Context, args []string) (string, error) {
	git, err := t.lookPath("git")
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, gitSummaryTimeout)
	defer cancel()
	cmd := directCommand(ctx, git, args)
	cmd.Dir = t.SB.Root
	cmd.Env = append(commandEnv(t.Environ, runtime.GOOS), directGitEnv...)
	cmd.WaitDelay = waitDelay
	out, err := cmd.Output()
	killLeftovers(cmd)
	return string(out), err
}

// staysInside reports whether every path a safe-list command touches resolves
// inside the workspace and not to a credential file. A diff is listed first,
// because git follows Windows junctions in tracked directories.
func (t *Tools) staysInside(ctx context.Context, fields []string) bool {
	diff := fields[0] == "git" && fields[1] == "diff"
	args := fields[1:]
	if fields[0] == "git" {
		args = fields[2:]
	}
	list := []string{"--name-only", "-z", "--no-renames", "--relative"}
	for _, arg := range args {
		if strings.HasPrefix(arg, "-") {
			if arg == "--staged" || arg == "--cached" {
				list = append(list, arg)
			}
			continue
		}
		// cmd.exe reads a slash in a dir argument as a switch.
		if !t.plainInside(arg) || fields[0] == "dir" && runtime.GOOS == "windows" && strings.Contains(arg, "/") {
			return false
		}
		list = append(list, arg)
	}
	if !diff {
		return true
	}
	gitArgs := hardenedGitArgs("diff", list)
	out, err := t.gitOutput(ctx, withSecretExcludes(gitArgs, len(gitArgs)-len(list), t.SB.Root))
	if err != nil {
		return false
	}
	for _, name := range strings.Split(strings.TrimSuffix(out, "\x00"), "\x00") {
		if !t.plainInside(name) {
			return false
		}
	}
	return true
}

// plainInside reports whether p resolves inside the workspace to something
// other than a credential file.
func (t *Tools) plainInside(p string) bool {
	real, err := t.SB.Resolve(p)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(t.SB.Root, real)
	return err == nil && !IsSecretPath(filepath.ToSlash(rel))
}
