package agent

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Furtsy/musechat/internal/state"
)

const (
	consentFile = "agent-consent"
	// consentMarker and ConsentVersion identify an accepted notice. Raise the
	// version whenever the notice changes so everyone is asked again.
	consentMarker  = "muse-agent-consent"
	ConsentVersion = 2
	consentMaxSize = 256
)

// ConsentNotice is shown once before the first run.
const ConsentNotice = `musechat agent is EXPERIMENTAL.

It sends the contents of files it reads and the output of commands it runs to
Meta's Muse service, as chat messages from your own account. Obvious secrets are
masked, but masking is best effort. Driving Muse with automation like this may
violate its terms of service, and your account could be limited or closed.

File tools only work inside the current folder, but a command you approve runs
with your full user permissions and can read or change files outside this folder.

It asks before every write and every command (unless you pass the flags that
skip a question).`

func consentLine() string {
	return fmt.Sprintf("%s v%d", consentMarker, ConsentVersion)
}

// ownerMismatch explains how to fix a state directory owned by someone else,
// as happens after running once with sudo or inside a container.
func ownerMismatch(dir string, have, want int) error {
	return fmt.Errorf("state directory is owned by uid %d, expected %d; run: sudo chown -R $USER %s (this usually happens after running with sudo or inside a container)", have, want, dir)
}

// HasConsent reports whether the current notice was accepted before. Only a
// regular file (not a symlink or directory) with the expected content counts.
func HasConsent(stateDir string) bool {
	if stateDir == "" {
		return false
	}
	path := filepath.Join(stateDir, consentFile)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > consentMaxSize {
		return false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	first, _, _ := strings.Cut(string(data), "\n")
	return strings.TrimSpace(first) == consentLine()
}

// RecordConsent stores the acceptance in the state directory. It never writes
// through a symlink: anything already at the path is removed first, and the new
// file is created exclusively with mode 0600.
func RecordConsent(stateDir string) error {
	if err := state.EnsureDir(stateDir); err != nil {
		return err
	}
	if err := checkStateDirOwner(stateDir); err != nil {
		return err
	}
	path := filepath.Join(stateDir, consentFile)
	if _, err := os.Lstat(path); err == nil {
		if err := os.Remove(path); err != nil {
			return fmt.Errorf("cannot replace existing %s: %w", path, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, werr := fmt.Fprintf(f, "%s\n%s\n", consentLine(), time.Now().UTC().Format(time.RFC3339))
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		_ = os.Remove(path)
	}
	return werr
}
