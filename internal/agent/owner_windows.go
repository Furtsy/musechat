//go:build windows

package agent

// checkStateDirOwner is a no-op on Windows, where the state directory lives in
// the user's profile and POSIX modes do not apply.
func checkStateDirOwner(string) error { return nil }
