package agent

import (
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
)

// statFunc is os.Stat; tests inject a fake.
type statFunc func(string) (fs.FileInfo, error)

// usableFile reports whether path is an executable regular file (symlinks are
// followed, as /bin/sh is usually one).
func usableFile(stat statFunc, path string, needExec bool) bool {
	info, err := stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	return !needExec || info.Mode().Perm()&0o111 != 0
}

// unixShell returns the absolute path of the POSIX shell. It never consults
// PATH or the current directory, so a planted "sh" cannot be picked up.
func unixShell(stat statFunc) (string, error) {
	for _, p := range []string{"/bin/sh", "/usr/bin/sh"} {
		if usableFile(stat, p, true) {
			return p, nil
		}
	}
	return "", errors.New("no system shell found at /bin/sh or /usr/bin/sh; refusing to run commands")
}

// windowsShell returns the absolute path of the system cmd.exe: System32 under
// SystemRoot, or ComSpec only when it lives under SystemRoot.
func windowsShell(getenv func(string) string, stat statFunc) (string, error) {
	root := getenv("SystemRoot")
	if root == "" || !filepath.IsAbs(root) {
		return "", errors.New("SystemRoot is not set to an absolute path; refusing to run commands")
	}
	root = filepath.Clean(root)
	primary := filepath.Join(root, "System32", "cmd.exe")
	if usableFile(stat, primary, false) {
		return primary, nil
	}
	if spec := getenv("ComSpec"); spec != "" && filepath.IsAbs(spec) {
		spec = filepath.Clean(spec)
		prefix := strings.ToLower(root) + string(filepath.Separator)
		if strings.HasPrefix(strings.ToLower(spec), prefix) && usableFile(stat, spec, false) {
			return spec, nil
		}
	}
	return "", errors.New("cmd.exe not found under SystemRoot; refusing to run commands")
}
