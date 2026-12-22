package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"

	"github.com/Furtsy/musechat/internal/skill"
)

const skillDirName = "musechat"

// skillCommand prints or installs the bundled agent skill.
func skillCommand(rest []string, f flags) error {
	action := "print"
	if len(rest) > 0 {
		action = rest[0]
	}
	switch action {
	case "print":
		if len(rest) > 1 {
			return usagef("skill print takes no arguments")
		}
		_, err := os.Stdout.Write(skill.Content)
		return err
	case "install":
		if len(rest) > 1 {
			return usagef("skill install takes no arguments; use --dir to change the destination")
		}
		target, err := skillTargetPath(f)
		if err != nil {
			return err
		}
		status, err := installSkillFile(target, skill.Content)
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintf(os.Stdout, "%s %s\n", status, target)
		return nil
	case "path":
		if len(rest) > 1 {
			return usagef("skill path takes no arguments; use --dir to change the destination")
		}
		target, err := skillTargetPath(f)
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintln(os.Stdout, target)
		return nil
	default:
		return usagef("unknown skill command %q (use print, install or path)", rest[0])
	}
}

// skillTargetPath resolves the installed SKILL.md path, honoring --dir.
func skillTargetPath(f flags) (string, error) {
	root := f.value("dir")
	if root == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("cannot determine home directory: %w", err)
		}
		root = filepath.Join(home, ".agents", "skills")
	}
	return filepath.Join(root, skillDirName, "SKILL.md"), nil
}

// installSkillFile writes content to target atomically and reports whether the
// skill was installed, updated or already current.
func installSkillFile(target string, content []byte) (string, error) {
	if current, err := os.ReadFile(target); err == nil {
		if string(current) == string(content) {
			// Repair the mode of an older install made with 0600. Best effort:
			// Windows does not enforce POSIX permission bits.
			if runtime.GOOS != "windows" {
				if err := os.Chmod(target, 0o644); err != nil {
					return "", err
				}
			}
			return "current", nil
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(dir, ".SKILL.md-*")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := tmp.Write(content); err != nil {
		_ = tmp.Close()
		return "", err
	}
	// CreateTemp uses 0600; the installed skill should be readable by other
	// tools. Windows only supports a best-effort mode change.
	if err := tmp.Chmod(0o644); err != nil && runtime.GOOS != "windows" {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	status := "installed"
	if _, err := os.Stat(target); err == nil {
		status = "updated"
	}
	if err := os.Rename(tmpName, target); err != nil {
		if runtime.GOOS != "windows" {
			return "", err
		}
		// Windows cannot rename over an existing file.
		if removeErr := os.Remove(target); removeErr != nil && !errors.Is(removeErr, fs.ErrNotExist) {
			return "", err
		}
		if renameErr := os.Rename(tmpName, target); renameErr != nil {
			return "", renameErr
		}
	}
	return status, nil
}
