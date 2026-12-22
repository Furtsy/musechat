// Package accounts stores multiple Muse sessions as independent JSON profiles.
// The active session remains state.Path(); profiles live under accounts/ so
// fan-out credentials stay separated and can be switched atomically.
package accounts

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Furtsy/musechat/internal/id"
	"github.com/Furtsy/musechat/internal/state"
	"github.com/Furtsy/musechat/internal/textutil"
)

type Info struct {
	ID        string `json:"id"`
	Label     string `json:"label"`
	UpdatedAt string `json:"updated_at,omitempty"`
	Current   bool   `json:"current"`
	// ViewerID and CookieHash identify the Muse account behind the profile so
	// signing in to the same account again reuses it. CookieHash is a digest of
	// hatch_sess, used when Muse did not report a viewer id. Older index entries
	// lack both and are filled in lazily.
	ViewerID   string `json:"viewer_id,omitempty"`
	CookieHash string `json:"cookie_hash,omitempty"`
	// AlreadySaved is reported to callers only; it is never stored in the index.
	AlreadySaved bool `json:"already_saved,omitempty"`
}

type index struct {
	Current  string `json:"current"`
	Accounts []Info `json:"accounts"`
}

const (
	maxLabelRunes = 80
	shortIDRunes  = 8
)

func indexPath() string {
	dir := state.Dir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "accounts.json")
}

func accountsDir() string {
	dir := state.Dir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "accounts")
}

func profilePath(accountID string) string {
	dir := accountsDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, accountID+".json")
}

func loadIndex() (index, error) {
	path := indexPath()
	if path == "" {
		return index{}, fmt.Errorf("cannot determine a state directory; set MUSE_STATE_DIR")
	}
	fileBytes, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return index{Accounts: []Info{}}, nil
		}
		return index{}, err
	}
	var value index
	if err := json.Unmarshal(fileBytes, &value); err != nil {
		return index{}, fmt.Errorf("accounts index is corrupt: %w", err)
	}
	if value.Accounts == nil {
		value.Accounts = []Info{}
	}
	return value, nil
}

func saveIndex(value index) error {
	if err := state.EnsureDir(state.Dir()); err != nil {
		return err
	}
	if value.Accounts == nil {
		value.Accounts = []Info{}
	}
	indexJSON, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return state.WriteFileAtomic(indexPath(), append(indexJSON, '\n'))
}

// upsertIndex adds or replaces info in the index and marks it current.
func upsertIndex(idx *index, info Info) {
	idx.Current = info.ID
	for i := range idx.Accounts {
		if idx.Accounts[i].ID == info.ID {
			idx.Accounts[i] = info
			return
		}
	}
	idx.Accounts = append(idx.Accounts, info)
}

func labelFor(st state.State, requested string) string {
	label := strings.TrimSpace(requested)
	if label == "" {
		label = strings.TrimSpace(st.AccountName)
	}
	if label == "" && st.ViewerID != "" {
		label = "Muse " + textutil.TruncateRunes(st.ViewerID, shortIDRunes)
	}
	if label == "" {
		label = "Muse"
	}
	return textutil.TruncateRunes(label, maxLabelRunes)
}

func copyFile(source, target string) error {
	fileBytes, err := os.ReadFile(source)
	if err != nil {
		return err
	}
	if err := state.EnsureDir(filepath.Dir(target)); err != nil {
		return err
	}
	return state.WriteFileAtomic(target, fileBytes)
}

func cookieHash(st state.State) string {
	value := st.Cookies["hatch_sess"]
	if value == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:16])
}

func newInfo(st state.State, label string) Info {
	return Info{
		ID:         st.AccountID,
		Label:      labelFor(st, label),
		UpdatedAt:  time.Now().UTC().Format(time.RFC3339Nano),
		Current:    true,
		ViewerID:   st.ViewerID,
		CookieHash: cookieHash(st),
	}
}

// sameAccount reports whether two entries identify the same Muse account. A
// viewer id match is enough on its own, since hatch_sess changes per login.
func sameAccount(a, b Info) bool {
	return (a.ViewerID != "" && a.ViewerID == b.ViewerID) ||
		(a.CookieHash != "" && a.CookieHash == b.CookieHash)
}

// identityOf returns the entry's identity, reading its profile for old entries
// that were saved before identities were recorded.
func identityOf(entry Info) Info {
	if entry.ViewerID != "" || entry.CookieHash != "" {
		return entry
	}
	profileJSON, err := os.ReadFile(profilePath(entry.ID))
	if err != nil {
		return entry
	}
	var saved state.State
	if json.Unmarshal(profileJSON, &saved) != nil {
		return entry
	}
	entry.ViewerID = saved.ViewerID
	entry.CookieHash = cookieHash(saved)
	return entry
}

// findSaved returns the index entry for want: by id first, then by identity.
func findSaved(idx index, want Info) (Info, bool) {
	if want.ID != "" {
		for _, entry := range idx.Accounts {
			if entry.ID == want.ID {
				return entry, true
			}
		}
	}
	for _, entry := range idx.Accounts {
		if sameAccount(identityOf(entry), want) {
			return entry, true
		}
	}
	return Info{}, false
}

// EnsureActive makes sure the current logged-in session has an account profile
// and is marked current. Existing single-session installs are migrated on first
// use.
func EnsureActive(label string) (Info, error) {
	st, err := state.Load()
	if err != nil {
		return Info{}, err
	}
	if !st.LoggedIn() {
		return Info{}, errors.New("not logged in")
	}
	if st.AccountID == "" {
		return SaveActive(label)
	}
	idx, err := loadIndex()
	if err != nil {
		return Info{}, err
	}
	info := newInfo(st, label)
	existing, found := findSaved(idx, Info{ID: st.AccountID})
	if found && strings.TrimSpace(label) == "" {
		info.Label = existing.Label
	}
	upsertIndex(&idx, info)
	if err := saveIndex(idx); err != nil {
		return Info{}, err
	}
	alreadySaved := found && profileExists(info.ID)
	if !profileExists(info.ID) {
		if err := copyFile(state.Path(), profilePath(info.ID)); err != nil {
			return Info{}, err
		}
	}
	info.AlreadySaved = alreadySaved
	return info, nil
}

// SaveActive copies the current session into its own profile and marks it
// current. When a saved profile already belongs to the same Muse account, that
// profile is reused and overwritten with the fresh session (its label is kept
// unless label is given) and the result has AlreadySaved set.
func SaveActive(label string) (Info, error) {
	st, err := state.Load()
	if err != nil {
		return Info{}, err
	}
	if !st.LoggedIn() {
		return Info{}, errors.New("not logged in")
	}
	idx, err := loadIndex()
	if err != nil {
		return Info{}, err
	}
	existing, found := findSaved(idx, newInfo(st, ""))
	if found {
		st.AccountID = existing.ID
	} else if st.AccountID == "" {
		st.AccountID = id.New()
	}
	alreadySaved := found && profileExists(st.AccountID)
	if err := state.Save(&st); err != nil {
		return Info{}, err
	}
	if err := copyFile(state.Path(), profilePath(st.AccountID)); err != nil {
		return Info{}, err
	}
	if found && strings.TrimSpace(label) == "" {
		label = existing.Label
	}
	info := newInfo(st, label)
	upsertIndex(&idx, info)
	if err := saveIndex(idx); err != nil {
		return Info{}, err
	}
	info.AlreadySaved = alreadySaved
	return info, nil
}

// List returns all saved accounts in stable label order.
func List() ([]Info, error) {
	idx, err := loadIndex()
	if err != nil {
		return nil, err
	}
	return listFrom(idx)
}

// Profile is a saved account together with its loaded session.
type Profile struct {
	Info  Info
	State state.State
}

// Profiles loads every saved account whose profile can be read and holds a
// session, in List order. Unreadable or logged-out profiles are skipped.
func Profiles() ([]Profile, error) {
	list, err := List()
	if err != nil {
		return nil, err
	}
	var out []Profile
	for _, info := range list {
		st, err := state.LoadFile(profilePath(info.ID))
		if err != nil || !st.LoggedIn() {
			continue
		}
		out = append(out, Profile{Info: info, State: st})
	}
	return out, nil
}

// SaveProfileState writes an updated session state back to one saved account's
// profile file without touching the active session file or the accounts index.
// Account rotation uses it when a profile's tokens, VM identity or cookies
// refresh. The profile must already exist, so a removed account is never
// resurrected, and callers must serialize updates per account.
func SaveProfileState(accountID string, st state.State) error {
	if accountID == "" {
		return errors.New("cannot save profile state without an account id")
	}
	if !profileExists(accountID) {
		return fmt.Errorf("saved account %q does not exist: %w", accountID, os.ErrNotExist)
	}
	dir := accountsDir()
	if dir == "" {
		return fmt.Errorf("cannot determine a state directory; set MUSE_STATE_DIR")
	}
	if err := state.EnsureDir(dir); err != nil {
		return err
	}
	st.AccountID = accountID
	st.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	profileJSON, err := json.MarshalIndent(&st, "", "  ")
	if err != nil {
		return err
	}
	return state.WriteFileAtomic(profilePath(accountID), append(profileJSON, '\n'))
}

// listFrom returns the indexed accounts whose profile file exists, current
// first and then by label.
func listFrom(idx index) ([]Info, error) {
	entries, err := os.ReadDir(accountsDir())
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	present := map[string]bool{}
	for _, entry := range entries {
		if !entry.IsDir() && filepath.Ext(entry.Name()) == ".json" {
			present[strings.TrimSuffix(entry.Name(), ".json")] = true
		}
	}
	out := make([]Info, 0, len(idx.Accounts))
	for _, info := range idx.Accounts {
		if present[info.ID] {
			info.Current = info.ID == idx.Current
			out = append(out, info)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Current != out[j].Current {
			return out[i].Current
		}
		return strings.ToLower(out[i].Label) < strings.ToLower(out[j].Label)
	})
	return out, nil
}

// Resolve maps a 1-based index, id or unique label to an account.
func Resolve(target string) (Info, error) {
	list, err := List()
	if err != nil {
		return Info{}, err
	}
	return findAccount(list, target)
}

func findAccount(list []Info, target string) (Info, error) {
	if number, err := strconv.Atoi(target); err == nil && number > 0 && number <= len(list) {
		return list[number-1], nil
	}
	for _, info := range list {
		if info.ID == target {
			return info, nil
		}
	}
	for _, info := range list {
		if strings.EqualFold(info.Label, target) {
			return info, nil
		}
	}
	return Info{}, fmt.Errorf("account %q not found", target)
}

func saveCurrentSession() error {
	st, err := state.Load()
	if err != nil {
		return err
	}
	if !st.LoggedIn() {
		return nil
	}
	_, err = SaveActive("")
	return err
}

// Switch copies a saved account over the active session file.
func Switch(target string) (Info, error) {
	info, err := Resolve(target)
	if err != nil {
		return Info{}, err
	}
	// A profile that is not valid session JSON would replace a working session.
	if !profileUsable(info.ID) {
		return Info{}, fmt.Errorf("saved account %q cannot be read; remove it with `musechat account remove` and sign in again", info.Label)
	}
	if err := saveCurrentSession(); err != nil {
		return Info{}, err
	}
	if err := copyFile(profilePath(info.ID), state.Path()); err != nil {
		return Info{}, err
	}
	idx, err := loadIndex()
	if err != nil {
		return Info{}, err
	}
	idx.Current = info.ID
	if err := saveIndex(idx); err != nil {
		return Info{}, err
	}
	info.Current = true
	return info, nil
}

func profileExists(accountID string) bool {
	info, err := os.Stat(profilePath(accountID))
	return err == nil && !info.IsDir()
}

// profileUsable reports whether a saved profile parses as a session file.
func profileUsable(accountID string) bool {
	_, err := state.LoadFile(profilePath(accountID))
	return err == nil
}

// Remove deletes a saved account. Removing the active account switches to the
// first remaining profile that still exists, or logs out when none do. The
// replacement session and the index are written before the removed profile is
// deleted, so a failure never loses the only copy of a session.
func Remove(target string) (Info, bool, error) {
	idx, err := loadIndex()
	if err != nil {
		return Info{}, false, err
	}
	list, err := listFrom(idx)
	if err != nil {
		return Info{}, false, err
	}
	info, err := findAccount(list, target)
	if err != nil {
		return Info{}, false, err
	}
	wasCurrent := idx.Current == info.ID
	remaining := accountsWithout(idx.Accounts, info.ID)
	idx.Accounts = remaining

	loggedOut := false
	if wasCurrent {
		idx.Current, err = activateFirstProfile(remaining)
		if err != nil {
			return Info{}, false, err
		}
		loggedOut = idx.Current == ""
	}
	if err := saveIndex(idx); err != nil {
		return Info{}, false, err
	}
	paths := []string{profilePath(info.ID)}
	if loggedOut {
		paths = append(paths, state.Path())
	}
	return info, wasCurrent, removeFiles(paths)
}

func accountsWithout(accounts []Info, accountID string) []Info {
	remaining := make([]Info, 0, len(accounts))
	for _, item := range accounts {
		if item.ID != accountID {
			remaining = append(remaining, item)
		}
	}
	return remaining
}

// activateFirstProfile makes the first account whose profile file exists the
// active session and returns its id, or "" when none does.
func activateFirstProfile(accounts []Info) (string, error) {
	for _, item := range accounts {
		if !profileExists(item.ID) || !profileUsable(item.ID) {
			continue
		}
		if err := copyFile(profilePath(item.ID), state.Path()); err != nil {
			return "", err
		}
		return item.ID, nil
	}
	return "", nil
}

// removeFiles deletes every path, ignoring files that are already gone, and
// reports all other failures together.
func removeFiles(paths []string) error {
	var errs []error
	for _, path := range paths {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// Logout ends the local session but keeps saved account profiles so they can be
// switched back to later. Use Remove when a profile should be deleted.
func Logout() error {
	var errs []error
	if err := saveCurrentSession(); err != nil {
		errs = append(errs, err)
	}
	idx, err := loadIndex()
	if err != nil {
		errs = append(errs, err)
	} else if idx.Current != "" {
		idx.Current = ""
		if err := saveIndex(idx); err != nil {
			errs = append(errs, err)
		}
	}
	if path := state.Path(); path != "" {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
