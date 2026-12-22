//go:build !windows

package agent

import "path/filepath"

// evalPath resolves every symlink in an existing path.
func evalPath(p string) (string, error) { return filepath.EvalSymlinks(p) }
