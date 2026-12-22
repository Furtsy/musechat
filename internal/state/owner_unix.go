//go:build unix

package state

import (
	"os"
	"syscall"
)

// fileOwner returns the uid that owns the file.
func fileOwner(info os.FileInfo) (int, bool) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return int(stat.Uid), true
}
