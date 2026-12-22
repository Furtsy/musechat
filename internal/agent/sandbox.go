package agent

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

// Sandbox confines every path the model names to one workspace root.
type Sandbox struct {
	// Root is the symlink-resolved absolute workspace directory.
	Root      string
	protected []string
	win       bool
	// fold compares paths case-insensitively (Windows and macOS).
	fold bool
	// verifyFold means a case-folded match is only a hint: macOS volumes can be
	// case-sensitive, so it must be confirmed with same.
	verifyFold bool
	// same reports whether two existing paths are the same file; nil means
	// os.Stat plus os.SameFile. An error means unknown.
	same func(a, b string) (bool, error)
	// resolve resolves symlinks of the existing part of an absolute path; nil
	// means resolveExisting.
	resolve func(abs string) (string, error)
}

// osSame is the default Sandbox.same.
func osSame(a, b string) (bool, error) {
	ia, err := os.Stat(a)
	if err != nil {
		return false, err
	}
	ib, err := os.Stat(b)
	if err != nil {
		return false, err
	}
	return os.SameFile(ia, ib), nil
}

// contains reports whether p equals root or lies below it. An exact match
// always counts. Where case folding is only a hint (macOS), a folded-only match
// is confirmed by checking that the leading part of p is the same directory as
// root; when that cannot be told, unknown is returned (callers pass the
// fail-closed answer for their question).
func (s *Sandbox) contains(root, p string, unknown bool) bool {
	if within(root, p, false) {
		return true
	}
	if !s.fold || !within(root, p, true) {
		return false
	}
	if !s.verifyFold {
		return true
	}
	same := s.same
	if same == nil {
		same = osSame
	}
	n := len(strings.Split(strings.TrimRight(root, string(filepath.Separator)), string(filepath.Separator)))
	parts := strings.Split(p, string(filepath.Separator))
	if len(parts) < n {
		return unknown
	}
	prefix := strings.Join(parts[:n], string(filepath.Separator))
	if prefix == "" {
		prefix = string(filepath.Separator)
	}
	ok, err := same(prefix, root)
	if err != nil {
		return unknown
	}
	return ok
}

// SandboxOptions tunes NewSandbox.
type SandboxOptions struct {
	AllowBroadRoot bool
	// Home is the user's home directory; "" means ask the OS.
	Home string
	// Protected directories (the agent's own state) are neither readable nor writable.
	Protected []string
	// Windows forces Windows path rules; tests use it, production leaves it false.
	Windows bool
}

var shortNameRe = regexp.MustCompile(`~[0-9]`)

var reservedNames = map[string]bool{"CON": true, "PRN": true, "AUX": true, "NUL": true, "CONIN$": true, "CONOUT$": true}

// NewSandbox resolves root and refuses a filesystem root or home directory
// (or any ancestor of it) unless AllowBroadRoot is set.
func NewSandbox(root string, opt SandboxOptions) (*Sandbox, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	real, err := evalPath(abs)
	if err != nil {
		return nil, fmt.Errorf("cannot open workspace %s: %w", abs, err)
	}
	s := &Sandbox{Root: real, win: opt.Windows || runtime.GOOS == "windows"}
	s.fold = s.win || runtime.GOOS == "darwin"
	s.verifyFold = runtime.GOOS == "darwin" && !opt.Windows
	if !opt.AllowBroadRoot {
		if err := s.checkNarrow(opt.Home); err != nil {
			return nil, err
		}
	}
	for _, dir := range opt.Protected {
		s.protected = append(s.protected, s.realOrSelf(dir))
	}
	return s, nil
}

func (s *Sandbox) checkNarrow(home string) error {
	if filepath.Dir(s.Root) == s.Root {
		return errors.New("refusing to run at a filesystem root; cd into a project or pass --allow-broad-root")
	}
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	if home != "" && s.contains(s.Root, s.realOrSelf(home), true) {
		return errors.New("refusing to run in your home directory (or above it); cd into a project or pass --allow-broad-root")
	}
	return nil
}

// realOrSelf resolves symlinks of the existing part of p.
func (s *Sandbox) realOrSelf(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		return p
	}
	if real, err := resolveExisting(abs); err == nil {
		return real
	}
	return abs
}

// within reports whether p equals root or lies below it.
func within(root, p string, fold bool) bool {
	if fold {
		root, p = strings.ToLower(root), strings.ToLower(p)
	}
	if p == root {
		return true
	}
	prefix := root
	if !strings.HasSuffix(prefix, string(filepath.Separator)) {
		prefix += string(filepath.Separator)
	}
	return strings.HasPrefix(p, prefix)
}

// cleanParts turns a model-supplied path into safe relative components.
func (s *Sandbox) cleanParts(p string) ([]string, error) {
	if strings.ContainsAny(p, "\x00\r\n") {
		return nil, errors.New("path contains control characters")
	}
	if s.win {
		p = strings.ReplaceAll(p, "\\", "/")
	}
	if filepath.IsAbs(p) || filepath.IsAbs(filepath.FromSlash(p)) {
		rel, err := s.absToRel(p)
		if err != nil {
			return nil, err
		}
		p = rel
	}
	if strings.HasPrefix(p, "/") {
		return nil, errors.New("absolute paths are not allowed")
	}
	var parts []string
	for _, part := range strings.Split(p, "/") {
		if part == "" || part == "." {
			continue
		}
		if err := s.checkComponent(part); err != nil {
			return nil, err
		}
		parts = append(parts, part)
	}
	return parts, nil
}

// absToRel accepts an absolute path only when it points inside the root.
func (s *Sandbox) absToRel(p string) (string, error) {
	native := filepath.Clean(filepath.FromSlash(p))
	if !s.contains(s.Root, native, false) {
		if s.win && strings.HasPrefix(native, `\\`) {
			// UNC and device paths can block on a network share or touch a
			// device. They are never inside a local root, and resolving them
			// would be the first network I/O, so reject before Lstat.
			return "", errors.New("absolute path is outside the workspace")
		}
		// The model may name the root through a symlink (macOS /tmp is
		// /private/tmp); resolve the existing part and compare again.
		resolve := s.resolve
		if resolve == nil {
			resolve = resolveExisting
		}
		real, err := resolve(native)
		if err != nil || !s.contains(s.Root, real, false) {
			return "", errors.New("absolute path is outside the workspace")
		}
		native = real
	}
	rel, err := filepath.Rel(s.Root, native)
	if err != nil {
		return "", errors.New("absolute path is outside the workspace")
	}
	return filepath.ToSlash(rel), nil
}

func (s *Sandbox) checkComponent(part string) error {
	switch {
	case part == "..":
		return errors.New("'..' is not allowed")
	case s.win && strings.ContainsAny(part, ":*?\"<>|"):
		return fmt.Errorf("%q contains a character that is not allowed (drive letter or stream syntax)", part)
	case strings.IndexFunc(part, func(r rune) bool { return r < 0x20 }) >= 0:
		return errors.New("path contains control characters")
	case strings.IndexFunc(part, isDeceptiveRune) >= 0:
		return errors.New("path contains control or direction-changing characters")
	}
	if !s.win {
		return nil
	}
	base := part
	if i := strings.IndexByte(base, '.'); i >= 0 {
		base = base[:i]
	}
	base = strings.ToUpper(strings.TrimRight(base, ". "))
	switch {
	case strings.HasSuffix(part, ".") || strings.HasSuffix(part, " "):
		return fmt.Errorf("%q ends with a dot or space", part)
	case shortNameRe.MatchString(part):
		return fmt.Errorf("%q looks like a Windows 8.3 short name", part)
	case reservedNames[base], isNumberedDevice(base):
		return fmt.Errorf("%q is a reserved device name", part)
	}
	return nil
}

// isDeceptiveRune matches DEL, the C1 controls and the bidirectional
// formatting characters that can disguise a path in a terminal.
func isDeceptiveRune(r rune) bool {
	return r >= 0x7f && r <= 0x9f || r == 0x061c || r == 0x200e || r == 0x200f ||
		r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069
}

// isNumberedDevice matches COM1-9 and LPT1-9, including the superscript digits
// Windows also treats as device numbers.
func isNumberedDevice(base string) bool {
	r := []rune(base)
	if len(r) != 4 || !strings.HasPrefix(base, "COM") && !strings.HasPrefix(base, "LPT") {
		return false
	}
	return r[3] >= '1' && r[3] <= '9' || r[3] == '\u00b9' || r[3] == '\u00b2' || r[3] == '\u00b3'
}

// resolveExisting resolves symlinks of the longest existing prefix of abs and
// re-appends the missing tail. A link that exists but cannot be resolved
// (dangling) is an error so a write cannot be redirected through it.
func resolveExisting(abs string) (string, error) {
	var tail []string
	cur := abs
	for {
		if _, lerr := os.Lstat(cur); lerr == nil {
			real, rerr := evalPath(cur)
			if rerr != nil {
				return "", fmt.Errorf("cannot resolve %s: %w", filepath.Base(cur), rerr)
			}
			for i := len(tail) - 1; i >= 0; i-- {
				real = filepath.Join(real, tail[i])
			}
			return real, nil
		} else if !os.IsNotExist(lerr) {
			return "", lerr
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", errors.New("path has no existing parent")
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}

// Resolve maps a model path to a real absolute path inside the root.
func (s *Sandbox) Resolve(p string) (string, error) {
	parts, err := s.cleanParts(p)
	if err != nil {
		return "", fmt.Errorf("path %q rejected: %w", p, err)
	}
	joined := filepath.Join(append([]string{s.Root}, parts...)...)
	real, err := resolveExisting(joined)
	if err != nil {
		return "", fmt.Errorf("path %q rejected: %w", p, err)
	}
	if !s.contains(s.Root, real, false) {
		return "", fmt.Errorf("path %q rejected: resolves outside the workspace", p)
	}
	for _, dir := range s.protected {
		if s.contains(dir, real, true) {
			return "", fmt.Errorf("path %q rejected: it is the agent's own state", p)
		}
	}
	return real, nil
}

// ResolveWrite is Resolve plus a ban on anything inside a .git directory.
func (s *Sandbox) ResolveWrite(p string) (string, error) {
	real, err := s.Resolve(p)
	if err != nil {
		return "", err
	}
	if s.InGit(real) {
		return "", fmt.Errorf("path %q rejected: writing into .git is not allowed", p)
	}
	return real, nil
}

// InGit reports whether any component below the root is .git.
func (s *Sandbox) InGit(real string) bool {
	rel, err := filepath.Rel(s.Root, real)
	if err != nil {
		return true
	}
	for _, part := range strings.Split(filepath.ToSlash(rel), "/") {
		if strings.EqualFold(strings.TrimRight(part, ". "), ".git") {
			return true
		}
	}
	return false
}

// Rel returns the slash-separated path of real relative to the root.
func (s *Sandbox) Rel(real string) string {
	rel, err := filepath.Rel(s.Root, real)
	if err != nil {
		return real
	}
	return filepath.ToSlash(rel)
}

func (s *Sandbox) isProtected(real string) bool {
	for _, dir := range s.protected {
		if s.contains(dir, real, true) {
			return true
		}
	}
	return false
}
