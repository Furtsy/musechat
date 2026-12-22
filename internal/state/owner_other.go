//go:build !unix

package state

import "os"

// fileOwner is unavailable off Unix; ownership checks are skipped.
func fileOwner(os.FileInfo) (int, bool) { return 0, false }
