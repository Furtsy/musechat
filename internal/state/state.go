// Package state stores the local Muse session outside the project so it can
// never be committed. The file holds cookies and VM tokens, so it is written
// with 0600 permissions on POSIX systems (Windows ignores the mode).
package state

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

const (
	appDir      = "muse-cli"
	legacyName  = ".muse-cli"
	sessionFile = "session.json"

	// schemaVersion is the state layout this build writes. A newer file must
	// not be silently rewritten in the old shape, which would drop fields.
	schemaVersion = 1
)

type Session struct {
	SessionID string `json:"session_id"`
	Title     string `json:"title"`
	UpdatedAt string `json:"updated_at"`
}

// State is the persisted session.
type State struct {
	Version        int               `json:"version"`
	CreatedAt      string            `json:"created_at"`
	UpdatedAt      string            `json:"updated_at"`
	Cookies        map[string]string `json:"cookies"`
	AccessToken    string            `json:"access_token"`
	ViewerID       string            `json:"viewer_id"`
	AccountID      string            `json:"account_id,omitempty"`
	AccountName    string            `json:"account_name,omitempty"`
	VMID           string            `json:"vm_id"`
	GatewayURL     string            `json:"gateway_url"`
	AuthToken      string            `json:"auth_token"`
	NotaryToken    string            `json:"notary_token"`
	NodeID         string            `json:"node_id"`
	CurrentSession string            `json:"current_session"`
	Sessions       []Session         `json:"sessions"`
	// DeletedSessions are tombstone ids of chats deleted locally. Save keeps
	// them out of merged session lists so another process's stale state cannot
	// resurrect a deleted chat. They persist in the state file for that reason.
	DeletedSessions []string `json:"deleted_sessions,omitempty"`
	// CurrentSessionCleared records that CurrentSession was deliberately
	// cleared (for example by deleting the open chat) so Save does not restore
	// it from the on-disk state.
	CurrentSessionCleared bool `json:"current_session_cleared,omitempty"`

	// base is the credential fingerprint of the session file when this value
	// was read from it, or "" for a state that never came from it. Save uses
	// it to notice that another musechat process signed in, out or switched
	// accounts in the meantime.
	base string
	// loadedCurrent is CurrentSession as read from or last written to disk.
	// Save compares it with CurrentSession to tell an explicit current-chat
	// change from an unchanged stale value.
	loadedCurrent string
	// explicit marks a state made by Clear for a login or logout: its new
	// credentials are the user's decision, not a stale copy.
	explicit bool
}

// MaxSessions caps the local list of recent chats.
const MaxSessions = 50

// credentials fingerprints who the state signs in as. A change means a
// login, logout, account switch or a server-rotated session cookie.
func (s State) credentials() string {
	if !s.LoggedIn() {
		return "-"
	}
	sum := sha256.Sum256([]byte(s.Cookies["hatch_sess"] + "\x00" + s.AccessToken + "\x00" + s.ViewerID + "\x00" + s.AccountID))
	return hex.EncodeToString(sum[:])
}

// Dir returns the active state directory. An explicit MUSE_STATE_DIR wins;
// otherwise the platform state directory is used. Existing installs that only
// have the legacy ~/.muse-cli directory keep using it until the new location
// exists, so upgrades do not look logged out and logout cannot resurrect the
// legacy session.
func Dir() string {
	home, _ := os.UserHomeDir()
	return pickDir(runtime.GOOS, os.Getenv, home)
}

func pickDir(goos string, getenv func(string) string, home string) string {
	if value := strings.TrimSpace(getenv("MUSE_STATE_DIR")); value != "" {
		return ExpandHome(value, home)
	}
	current := defaultDir(goos, getenv, home)
	if current == "" {
		return ""
	}
	if home == "" {
		return current
	}
	legacy := filepath.Join(home, legacyName)
	if isDir(current) || !hasState(legacy) {
		return current
	}
	return legacy
}

// ExpandHome turns a leading "~" or "~/" into home and makes the result
// absolute. It returns "" when the value starts with "~" but home is unknown,
// because a literal "~" directory would land inside the working directory.
// Shells do not expand "~" in --state-dir=~/x or in a quoted environment value.
func ExpandHome(value, home string) string {
	if value == "~" || strings.HasPrefix(value, "~/") || strings.HasPrefix(value, `~\`) {
		if home == "" {
			return ""
		}
		value = filepath.Join(home, value[1:])
	}
	absolute, err := filepath.Abs(value)
	if err != nil {
		return ""
	}
	return absolute
}

// ExpandHomeFromEnv is ExpandHome with the current user's home directory.
func ExpandHomeFromEnv(value string) string {
	home, _ := os.UserHomeDir()
	return ExpandHome(strings.TrimSpace(value), home)
}

func defaultDir(goos string, getenv func(string) string, home string) string {
	// XDG is a Unix convention. Honour an absolute XDG_STATE_HOME on macOS too,
	// where developers often share the same shell configuration as on Linux.
	if goos != "windows" {
		if value := strings.TrimSpace(getenv("XDG_STATE_HOME")); filepath.IsAbs(value) {
			return filepath.Join(value, appDir)
		}
	}
	switch goos {
	case "windows":
		value := strings.TrimSpace(getenv("LOCALAPPDATA"))
		if value == "" {
			if home == "" {
				return ""
			}
			value = filepath.Join(home, "AppData", "Local")
		}
		return filepath.Join(value, appDir)
	case "darwin":
		if home == "" {
			return ""
		}
		return filepath.Join(home, "Library", "Application Support", appDir)
	default:
		if home == "" {
			return ""
		}
		return filepath.Join(home, ".local", "state", appDir)
	}
}

func hasState(dir string) bool {
	for _, name := range []string{sessionFile, "accounts.json"} {
		info, err := os.Stat(filepath.Join(dir, name))
		if err == nil && !info.IsDir() {
			return true
		}
	}
	info, err := os.Stat(filepath.Join(dir, "accounts"))
	return err == nil && info.IsDir()
}

func isDir(dir string) bool {
	info, err := os.Stat(dir)
	return err == nil && info.IsDir()
}

// Path returns the session file path, or "" when no absolute state directory
// can be determined. Callers must not fall back to a relative path.
func Path() string {
	dir := Dir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, sessionFile)
}

// EnsureDir creates the state directory when missing and enforces private
// permissions on POSIX systems.
func EnsureDir(dir string) error {
	home, _ := os.UserHomeDir()
	if err := checkSudo(os.Geteuid(), os.Getenv, runtime.GOOS, home, dir); err != nil {
		return err
	}
	return ensureDir(dir, runtime.GOOS, os.Geteuid(), fileOwner)
}

// rootHome is root's home directory, which sudo normally leaves in HOME.
func rootHome(goos string) string {
	if goos == "darwin" {
		return "/var/root"
	}
	return "/root"
}

// checkSudo refuses to write root-owned files into another user's home: it
// happens when `sudo musechat ...` keeps the caller's HOME. A state directory
// outside that home (an explicit MUSE_STATE_DIR) is fine.
func checkSudo(euid int, getenv func(string) string, goos, home, dir string) error {
	sudoUID := getenv("SUDO_UID")
	if euid != 0 || sudoUID == "" || sudoUID == "0" || goos == "windows" {
		return nil
	}
	if home == "" || filepath.ToSlash(filepath.Clean(home)) == rootHome(goos) {
		return nil
	}
	rel, err := filepath.Rel(home, dir)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil
	}
	return fmt.Errorf("running as root through sudo with HOME=%s would create root-owned files in %s; run musechat without sudo, or use `sudo -H`, or set MUSE_STATE_DIR to a directory outside that home", home, dir)
}

// ensureDir is EnsureDir with the platform, effective uid and owner lookup injected.
func ensureDir(dir, goos string, euid int, ownerOf func(os.FileInfo) (int, bool)) error {
	if dir == "" {
		return fmt.Errorf("cannot determine a state directory; set MUSE_STATE_DIR")
	}
	info, err := os.Stat(dir)
	switch {
	case err == nil:
		if !info.IsDir() {
			return fmt.Errorf("state path %s is not a directory", dir)
		}
	case os.IsNotExist(err):
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		if info, err = os.Stat(dir); err != nil {
			return err
		}
	default:
		return err
	}
	if goos == "windows" {
		return nil
	}
	if uid, ok := ownerOf(info); ok && euid != 0 && uid != euid {
		return fmt.Errorf("state directory %s is owned by uid %d; run: sudo chown -R $USER %s", dir, uid, dir)
	}
	return os.Chmod(dir, 0o700)
}

// Empty returns a new state with the current timestamp.
func Empty() State {
	return State{
		Version:   1,
		CreatedAt: time.Now().UTC().Format(time.RFC3339Nano),
		Cookies:   map[string]string{},
		Sessions:  []Session{},
	}
}

// Load reads the state file, returning Empty when it does not exist.
func Load() (State, error) {
	file := Path()
	if file == "" {
		return State{}, fmt.Errorf("cannot determine a state directory; set MUSE_STATE_DIR")
	}
	st, err := LoadFile(file)
	if err == nil {
		st.base = st.credentials()
	}
	return st, err
}

// LoadFile reads the session file at an explicit path, returning Empty when it
// does not exist. Unlike Load it never consults the environment.
func LoadFile(file string) (State, error) {
	fileBytes, err := os.ReadFile(file)
	if err != nil {
		if os.IsNotExist(err) {
			return Empty(), nil
		}
		return State{}, fmt.Errorf("cannot read state file %s: %w", file, err)
	}
	if trimmed := bytes.TrimSpace(fileBytes); len(trimmed) == 0 || trimmed[0] != '{' {
		return State{}, fmt.Errorf("state file is corrupt: %s (expected a JSON object)", file)
	}
	var loaded State
	if err := json.Unmarshal(fileBytes, &loaded); err != nil {
		return State{}, fmt.Errorf("state file is corrupt: %s: %w", file, err)
	}
	if loaded.Version > schemaVersion {
		return State{}, fmt.Errorf("state file %s uses schema %d, but this build supports %d; upgrade musechat", file, loaded.Version, schemaVersion)
	}
	if loaded.Version == 0 {
		loaded.Version = schemaVersion
	}
	if loaded.CreatedAt == "" {
		loaded.CreatedAt = Empty().CreatedAt
	}
	if loaded.Cookies == nil {
		loaded.Cookies = map[string]string{}
	}
	if loaded.Sessions == nil {
		loaded.Sessions = []Session{}
	}
	if loaded.CurrentSessionCleared && loaded.CurrentSession != "" {
		loaded.CurrentSessionCleared = false
	}
	loaded.loadedCurrent = loaded.CurrentSession
	return loaded, nil
}

// WriteFileAtomic writes content to path through a private temporary file in the
// same directory, so readers never see a partial file. The directory must exist.
func WriteFileAtomic(path string, content []byte) error {
	tempFile, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*.tmp")
	if err != nil {
		return fmt.Errorf("cannot create temporary file: %w", err)
	}
	tmpName := tempFile.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if runtime.GOOS != "windows" {
		if err := tempFile.Chmod(0o600); err != nil {
			_ = tempFile.Close()
			return fmt.Errorf("cannot secure %s: %w", path, err)
		}
	}
	if _, err := tempFile.Write(content); err != nil {
		_ = tempFile.Close()
		return fmt.Errorf("cannot write %s: %w", path, err)
	}
	if err := fsync(tempFile); err != nil {
		_ = tempFile.Close()
		return fmt.Errorf("cannot flush %s: %w", path, err)
	}
	if err := tempFile.Close(); err != nil {
		return fmt.Errorf("cannot close %s: %w", path, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("cannot replace %s: %w", path, err)
	}
	syncDir(filepath.Dir(path))
	return nil
}

// fsync is a variable so tests can observe it.
var fsync = func(f *os.File) error { return f.Sync() }

// syncDir flushes the directory entry of the renamed file. It is best effort:
// Windows cannot open a directory for syncing, and a failure here must not
// undo a rename that already happened.
func syncDir(dir string) {
	if runtime.GOOS == "windows" {
		return
	}
	d, err := os.Open(dir)
	if err != nil {
		return
	}
	_ = fsync(d)
	_ = d.Close()
}

// Save writes s to the session file. Several musechat processes may run at
// once (a long-lived `serve` or `mcp`, the chat, one-shot asks), each holding
// the state it loaded at start, so Save holds a lock and reconciles with the
// file instead of overwriting it blindly:
//
//   - When another process signed out since s was loaded, nothing is written
//     unless s is itself a login or logout (made by Clear): a stale process
//     must not sign the user back in.
//   - When another process signed in or switched accounts, the file keeps the
//     newer credentials unless s is itself a login, and s's chat list is
//     merged in when the account is the same.
//   - Otherwise s is written, with the chat lists of both merged so that
//     concurrent processes do not drop each other's recent chats.
func Save(s *State) error {
	dir := Dir()
	if err := EnsureDir(dir); err != nil {
		return fmt.Errorf("cannot create state directory %s: %w", dir, err)
	}
	file := filepath.Join(dir, sessionFile)
	unlock, err := lockState(file)
	if err != nil {
		return err
	}
	defer unlock()

	out := *s
	disk, diskErr := LoadFile(file)
	if diskErr == nil && s.base != "" {
		onDisk := disk.credentials()
		switch {
		case onDisk == s.base:
			// Nobody else changed who is signed in.
		case s.explicit:
			// This process is the login or logout; its choice stands.
		case onDisk == "-":
			// Signed out elsewhere. Even a cookie the server rotated in this
			// process must not sign the user back in.
			return nil
		default:
			out = disk
		}
		if sameAccount(*s, disk) {
			tombstones := mergeTombstones(s.DeletedSessions, disk.DeletedSessions)
			out.Sessions = dropTombstoned(mergeSessions(s.Sessions, disk.Sessions), tombstones)
			out.DeletedSessions = tombstones
			// An explicit clear (or a clear from the on-disk state when this
			// process still carries the same unchanged current chat) must win
			// over a stale non-empty CurrentSession.
			cleared := s.CurrentSessionCleared
			if (disk.CurrentSessionCleared || containsString(tombstones, disk.CurrentSession)) &&
				s.CurrentSession == s.loadedCurrent && !cleared {
				cleared = true
			}
			if cleared {
				out.CurrentSession = ""
			} else if out.CurrentSession == "" {
				out.CurrentSession = disk.CurrentSession
			}
			if containsString(tombstones, out.CurrentSession) {
				out.CurrentSession = ""
				cleared = true
			}
			out.CurrentSessionCleared = cleared && out.CurrentSession == ""
		}
	}
	if tombstones := uniqueStrings(out.DeletedSessions); len(tombstones) > 0 {
		out.DeletedSessions = tombstones
		out.Sessions = dropTombstoned(out.Sessions, tombstones)
		if containsString(tombstones, out.CurrentSession) {
			out.CurrentSession = ""
			out.CurrentSessionCleared = true
		}
	}
	if out.CurrentSession != "" {
		out.CurrentSessionCleared = false
	}
	out.base, out.explicit = "", false
	out.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	sessionJSON, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return fmt.Errorf("cannot encode state: %w", err)
	}
	if err := WriteFileAtomic(file, append(sessionJSON, '\n')); err != nil {
		return err
	}
	s.UpdatedAt = out.UpdatedAt
	s.DeletedSessions = out.DeletedSessions
	s.CurrentSessionCleared = out.CurrentSessionCleared
	if out.CurrentSession == s.CurrentSession {
		s.loadedCurrent = out.CurrentSession
	}
	s.base, s.explicit = out.credentials(), false
	return nil
}

// lockState takes the lock that serialises writers of the session file. The
// lock lives in a sibling file because the session file itself is replaced by
// rename on every save.
func lockState(file string) (func(), error) {
	lock, err := os.OpenFile(file+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("cannot open state lock: %w", err)
	}
	if err := lockFile(lock); err != nil {
		_ = lock.Close()
		return nil, fmt.Errorf("cannot lock state: %w", err)
	}
	return func() {
		_ = unlockFile(lock)
		_ = lock.Close()
	}, nil
}

// LockFile acquires the same cross-process advisory lock Save uses, keyed by
// path through a sibling "<path>.lock" file. The returned function releases
// it. Callers must ensure the parent directory exists first.
func LockFile(path string) (func(), error) {
	return lockState(path)
}

// MarkSessionDeleted removes sessionID from the local chat list and records a
// tombstone so Save drops it from merges with other processes' stale states.
// Deleting the current chat also clears CurrentSession explicitly.
func (s *State) MarkSessionDeleted(sessionID string) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return
	}
	kept := s.Sessions[:0]
	for _, session := range s.Sessions {
		if session.SessionID != sessionID {
			kept = append(kept, session)
		}
	}
	s.Sessions = kept
	s.DeletedSessions = uniqueStrings(append(s.DeletedSessions, sessionID))
	if s.CurrentSession == sessionID {
		s.ClearCurrentSession()
	} else if s.CurrentSession != "" {
		s.CurrentSessionCleared = false
	}
}

// ClearCurrentSession clears CurrentSession explicitly so Save does not fill
// it back in from the on-disk state.
func (s *State) ClearCurrentSession() {
	s.CurrentSession = ""
	s.CurrentSessionCleared = true
}

func uniqueStrings(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func mergeTombstones(lists ...[]string) []string {
	var all []string
	for _, list := range lists {
		all = append(all, list...)
	}
	return uniqueStrings(all)
}

func dropTombstoned(sessions []Session, tombstones []string) []Session {
	if len(tombstones) == 0 {
		return sessions
	}
	kept := sessions[:0]
	for _, session := range sessions {
		if !containsString(tombstones, session.SessionID) {
			kept = append(kept, session)
		}
	}
	return kept
}

// sameAccount reports whether two states sign in as the same Muse user, so
// their chat lists can be combined.
func sameAccount(a, b State) bool {
	if !a.LoggedIn() || !b.LoggedIn() {
		return false
	}
	if a.ViewerID != "" && b.ViewerID != "" {
		return a.ViewerID == b.ViewerID
	}
	return a.credentials() == b.credentials()
}

// mergeSessions combines two recent-chat lists: one entry per chat, the newer
// update winning, newest first, capped at MaxSessions.
func mergeSessions(ours, theirs []Session) []Session {
	byID := make(map[string]Session, len(ours)+len(theirs))
	order := make([]string, 0, len(ours)+len(theirs))
	for _, list := range [][]Session{ours, theirs} {
		for _, session := range list {
			if session.SessionID == "" {
				continue
			}
			existing, seen := byID[session.SessionID]
			if !seen {
				order = append(order, session.SessionID)
				byID[session.SessionID] = session
				continue
			}
			if session.UpdatedAt > existing.UpdatedAt {
				if session.Title == "" {
					session.Title = existing.Title
				}
				byID[session.SessionID] = session
			} else if existing.Title == "" && session.Title != "" {
				existing.Title = session.Title
				byID[session.SessionID] = existing
			}
		}
	}
	merged := make([]Session, 0, len(order))
	for _, sessionID := range order {
		merged = append(merged, byID[sessionID])
	}
	sort.SliceStable(merged, func(i, j int) bool { return merged[i].UpdatedAt > merged[j].UpdatedAt })
	if len(merged) > MaxSessions {
		merged = merged[:MaxSessions]
	}
	return merged
}

// Clear returns a fresh identity while preserving the original creation time.
func Clear(old State) State {
	fresh := Empty()
	if old.CreatedAt != "" {
		fresh.CreatedAt = old.CreatedAt
	}
	// A deliberate login or logout replaces the credentials it started from.
	fresh.base, fresh.explicit = old.base, true
	return fresh
}

// LoggedIn reports whether the state holds usable credentials.
func (s State) LoggedIn() bool {
	return s.AccessToken != "" || s.Cookies["hatch_sess"] != ""
}

// Public is the safe subset printed by `musechat status --json`.
type Public struct {
	LoggedIn       bool   `json:"logged_in"`
	ViewerID       string `json:"viewer_id,omitempty"`
	VMID           string `json:"vm_id,omitempty"`
	GatewayURL     string `json:"gateway_url,omitempty"`
	CurrentSession string `json:"current_session,omitempty"`
	Sessions       int    `json:"sessions"`
	UpdatedAt      string `json:"updated_at,omitempty"`
}

// PublicState returns the non-secret state summary.
func PublicState(s State) Public {
	return Public{
		LoggedIn:       s.LoggedIn(),
		ViewerID:       s.ViewerID,
		VMID:           s.VMID,
		GatewayURL:     s.GatewayURL,
		CurrentSession: s.CurrentSession,
		Sessions:       len(s.Sessions),
		UpdatedAt:      s.UpdatedAt,
	}
}
