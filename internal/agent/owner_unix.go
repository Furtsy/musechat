//go:build unix

package agent

import (
	"fmt"
	"os"
	"syscall"
)

// checkStateDirOwner fails closed unless the state directory belongs to the
// current user and is not accessible to anyone else.
func checkStateDirOwner(dir string) error {
	info, err := os.Stat(dir)
	if err != nil {
		return err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("cannot read the owner of state directory %s; refusing to store consent", dir)
	}
	if int(st.Uid) != os.Geteuid() {
		return ownerMismatch(dir, int(st.Uid), os.Geteuid())
	}
	if info.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("state directory %s is not private (mode %o); refusing to store consent", dir, info.Mode().Perm())
	}
	return nil
}
