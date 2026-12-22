//go:build !unix && !windows

package state

import "os"

// Platforms without a file lock fall back to last-writer-wins.
func lockFile(*os.File) error   { return nil }
func unlockFile(*os.File) error { return nil }
