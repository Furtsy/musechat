package accounts

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/Furtsy/musechat/internal/state"
)

func TestSaveListSwitchRemove(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())

	first := state.Empty()
	first.Cookies["hatch_sess"] = "first"
	if err := state.Save(&first); err != nil {
		t.Fatal(err)
	}
	one, err := SaveActive("One")
	if err != nil {
		t.Fatal(err)
	}

	second := state.Empty()
	second.Cookies["hatch_sess"] = "second"
	if err := state.Save(&second); err != nil {
		t.Fatal(err)
	}
	two, err := SaveActive("Two")
	if err != nil {
		t.Fatal(err)
	}

	list, err := List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("list = %#v", list)
	}
	if !list[0].Current {
		t.Fatalf("active account is not first: %#v", list)
	}

	if _, err := Switch(one.ID); err != nil {
		t.Fatal(err)
	}
	active, err := state.Load()
	if err != nil {
		t.Fatal(err)
	}
	if active.Cookies["hatch_sess"] != "first" {
		t.Fatalf("switch loaded %q", active.Cookies["hatch_sess"])
	}
	if _, wasCurrent, err := Remove(two.ID); err != nil || wasCurrent {
		t.Fatalf("remove non-current: wasCurrent=%v err=%v", wasCurrent, err)
	}
	if _, wasCurrent, err := Remove(one.ID); err != nil || !wasCurrent {
		t.Fatalf("remove current: wasCurrent=%v err=%v", wasCurrent, err)
	}
	remaining, err := List()
	if err != nil || len(remaining) != 0 {
		t.Fatalf("remaining = %#v err=%v", remaining, err)
	}
}

func TestSaveProfileStateKeepsActiveAndIndexIntact(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	first := state.Empty()
	first.Cookies["hatch_sess"] = "first"
	if err := state.Save(&first); err != nil {
		t.Fatal(err)
	}
	one, err := SaveActive("One")
	if err != nil {
		t.Fatal(err)
	}
	second := state.Empty()
	second.Cookies["hatch_sess"] = "second"
	if err := state.Save(&second); err != nil {
		t.Fatal(err)
	}
	if _, err := SaveActive("Two"); err != nil {
		t.Fatal(err)
	}

	activeBefore, err := state.Load()
	if err != nil {
		t.Fatal(err)
	}
	indexBefore, err := os.ReadFile(indexPath())
	if err != nil {
		t.Fatal(err)
	}

	updated, err := state.LoadFile(profilePath(one.ID))
	if err != nil {
		t.Fatal(err)
	}
	updated.VMID = "vm-refreshed"
	updated.AuthToken = "auth-refreshed"
	updated.NotaryToken = "notary-refreshed"
	updated.Cookies["hatch_sess"] = "refreshed"
	if err := SaveProfileState(one.ID, updated); err != nil {
		t.Fatal(err)
	}

	saved, err := state.LoadFile(profilePath(one.ID))
	if err != nil {
		t.Fatal(err)
	}
	if saved.VMID != "vm-refreshed" || saved.AuthToken != "auth-refreshed" || saved.NotaryToken != "notary-refreshed" || saved.Cookies["hatch_sess"] != "refreshed" {
		t.Fatalf("saved profile = %+v", saved)
	}
	if saved.AccountID != one.ID {
		t.Fatalf("profile account id = %q, want %q", saved.AccountID, one.ID)
	}

	activeAfter, err := state.Load()
	if err != nil {
		t.Fatal(err)
	}
	if activeAfter.Cookies["hatch_sess"] != activeBefore.Cookies["hatch_sess"] || activeAfter.VMID != activeBefore.VMID || activeAfter.AccountID != activeBefore.AccountID {
		t.Fatalf("active session changed: before %+v after %+v", activeBefore, activeAfter)
	}
	indexAfter, err := os.ReadFile(indexPath())
	if err != nil {
		t.Fatal(err)
	}
	if string(indexAfter) != string(indexBefore) {
		t.Fatalf("accounts index changed:\nbefore: %s\nafter: %s", indexBefore, indexAfter)
	}

	if err := SaveProfileState("missing-account", updated); err == nil {
		t.Fatal("saving a missing profile should fail")
	}
	if _, err := os.Stat(profilePath("missing-account")); !os.IsNotExist(err) {
		t.Fatalf("missing profile was created: %v", err)
	}
}

func TestResolveDoesNotTreatUUIDPrefixAsNumber(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())

	first := state.Empty()
	first.Cookies["hatch_sess"] = "first"
	first.AccountID = "1fba325e-53ae-4e82-8549-8717be1f64a1"
	first.AccountName = "Two"
	if err := state.Save(&first); err != nil {
		t.Fatal(err)
	}
	if _, err := SaveActive("Two"); err != nil {
		t.Fatal(err)
	}

	second := state.Empty()
	second.Cookies["hatch_sess"] = "second"
	second.AccountID = "534f3ccd-8dd7-41ae-be2b-1423d38dd2d6"
	second.AccountName = "One"
	if err := state.Save(&second); err != nil {
		t.Fatal(err)
	}
	if _, err := SaveActive("One"); err != nil {
		t.Fatal(err)
	}

	info, err := Resolve(first.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	if info.ID != first.AccountID {
		t.Fatalf("Resolve(%q) = %q", first.AccountID, info.ID)
	}
}

func TestSwitchSavesUnsavedSession(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())

	one := state.Empty()
	one.Cookies["hatch_sess"] = "one"
	one.AccountID = "one"
	if err := state.Save(&one); err != nil {
		t.Fatal(err)
	}
	if _, err := SaveActive("One"); err != nil {
		t.Fatal(err)
	}

	two := state.Empty()
	two.Cookies["hatch_sess"] = "two"
	two.AccountID = "two"
	if err := state.Save(&two); err != nil {
		t.Fatal(err)
	}
	if _, err := SaveActive("Two"); err != nil {
		t.Fatal(err)
	}

	if _, err := Switch("One"); err != nil {
		t.Fatal(err)
	}
	live, err := state.Load()
	if err != nil {
		t.Fatal(err)
	}
	live.VMID = "fresh-vm"
	if err := state.Save(&live); err != nil {
		t.Fatal(err)
	}

	if _, err := Switch("Two"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(accountsDir(), "one.json"))
	if err != nil {
		t.Fatal(err)
	}
	var saved state.State
	if err := json.Unmarshal(data, &saved); err != nil {
		t.Fatal(err)
	}
	if saved.VMID != "fresh-vm" {
		t.Fatalf("profile VMID = %q, want fresh-vm", saved.VMID)
	}
}

func TestLogoutKeepsSavedProfiles(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())

	first := state.Empty()
	first.Cookies["hatch_sess"] = "first"
	if err := state.Save(&first); err != nil {
		t.Fatal(err)
	}
	one, err := SaveActive("One")
	if err != nil {
		t.Fatal(err)
	}

	second := state.Empty()
	second.Cookies["hatch_sess"] = "second"
	if err := state.Save(&second); err != nil {
		t.Fatal(err)
	}
	two, err := SaveActive("Two")
	if err != nil {
		t.Fatal(err)
	}

	if err := Logout(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(accountsDir(), two.ID+".json")); err != nil {
		t.Fatalf("active profile was removed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(accountsDir(), one.ID+".json")); err != nil {
		t.Fatalf("other profile was removed: %v", err)
	}
	if _, err := os.Stat(state.Path()); !os.IsNotExist(err) {
		t.Fatalf("session still exists: %v", err)
	}
	list, err := List()
	if err != nil || len(list) != 2 {
		t.Fatalf("remaining = %#v err=%v", list, err)
	}
	for _, info := range list {
		if info.Current {
			t.Fatalf("logout left an active account: %#v", list)
		}
	}
}

func saveAccount(t *testing.T, cookie, label string) Info {
	t.Helper()
	st := state.Empty()
	st.Cookies["hatch_sess"] = cookie
	if err := state.Save(&st); err != nil {
		t.Fatal(err)
	}
	info, err := SaveActive(label)
	if err != nil {
		t.Fatal(err)
	}
	return info
}

func TestRemoveCurrentSwitchesToExistingProfile(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	one := saveAccount(t, "one", "A one")
	two := saveAccount(t, "two", "B two")
	three := saveAccount(t, "three", "C three")
	if _, err := Switch(one.ID); err != nil {
		t.Fatal(err)
	}
	// two is still in the index but its profile file is gone.
	if err := os.Remove(filepath.Join(accountsDir(), two.ID+".json")); err != nil {
		t.Fatal(err)
	}
	if _, wasCurrent, err := Remove(one.ID); err != nil || !wasCurrent {
		t.Fatalf("remove: wasCurrent=%v err=%v", wasCurrent, err)
	}
	active, err := state.Load()
	if err != nil || active.Cookies["hatch_sess"] != "three" {
		t.Fatalf("active = %#v err = %v", active, err)
	}
	idx, err := loadIndex()
	if err != nil || idx.Current != three.ID {
		t.Fatalf("index = %#v err = %v", idx, err)
	}
	if _, err := os.Stat(filepath.Join(accountsDir(), one.ID+".json")); !os.IsNotExist(err) {
		t.Fatalf("removed profile still exists: %v", err)
	}
}

func TestRemoveKeepsProfileWhenReplacementCopyFails(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	one := saveAccount(t, "one", "A one")
	saveAccount(t, "two", "B two")
	if _, err := Switch(one.ID); err != nil {
		t.Fatal(err)
	}
	// A non-empty directory at the session path makes the replacement copy fail.
	if err := os.Remove(state.Path()); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(state.Path(), "block"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Remove(one.ID); err == nil {
		t.Fatal("remove succeeded although the replacement could not be activated")
	}
	if _, err := os.Stat(filepath.Join(accountsDir(), one.ID+".json")); err != nil {
		t.Fatalf("profile was deleted despite the failure: %v", err)
	}
	idx, err := loadIndex()
	if err != nil || idx.Current != one.ID || len(idx.Accounts) != 2 {
		t.Fatalf("index changed despite the failure: %#v err = %v", idx, err)
	}
}

func TestLabelForTruncatesOnRuneBoundary(t *testing.T) {
	label := labelFor(state.Empty(), strings.Repeat("ç", 100))
	if len([]rune(label)) != maxLabelRunes || !utf8.ValidString(label) {
		t.Fatalf("label = %q", label)
	}
	st := state.Empty()
	st.ViewerID = strings.Repeat("ğ", 20)
	if got := labelFor(st, ""); got != "Muse "+strings.Repeat("ğ", shortIDRunes) {
		t.Fatalf("viewer label = %q", got)
	}
}

// login mimics a fresh login: state.Clear drops the account id, so the saved
// profile must be found again by identity.
func login(t *testing.T, viewer, cookie string) state.State {
	t.Helper()
	st := state.Empty()
	st.ViewerID = viewer
	st.Cookies["hatch_sess"] = cookie
	if err := state.Save(&st); err != nil {
		t.Fatal(err)
	}
	return st
}

func mustList(t *testing.T) []Info {
	t.Helper()
	list, err := List()
	if err != nil {
		t.Fatal(err)
	}
	return list
}

func TestSameViewerTwiceIsOneProfile(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	login(t, "viewer-a", "cookie-1")
	first, err := SaveActive("Work")
	if err != nil || first.AlreadySaved {
		t.Fatalf("first = %#v err = %v", first, err)
	}
	// The same account signs in again with a rotated cookie.
	login(t, "viewer-a", "cookie-2")
	second, err := SaveActive("")
	if err != nil {
		t.Fatal(err)
	}
	if second.ID != first.ID || !second.AlreadySaved || second.Label != "Work" || !second.Current {
		t.Fatalf("second = %#v, first = %#v", second, first)
	}
	if list := mustList(t); len(list) != 1 {
		t.Fatalf("list = %#v", list)
	}
	profile, err := os.ReadFile(profilePath(first.ID))
	if err != nil || !strings.Contains(string(profile), "cookie-2") {
		t.Fatalf("profile not refreshed: %s err=%v", profile, err)
	}
	active, _ := state.Load()
	if active.AccountID != first.ID {
		t.Fatalf("active account id = %q", active.AccountID)
	}
}

func TestDifferentViewersAreTwoProfiles(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	login(t, "viewer-a", "cookie-1")
	a, _ := SaveActive("")
	login(t, "viewer-b", "cookie-2")
	b, err := SaveActive("")
	if err != nil || b.AlreadySaved || b.ID == a.ID {
		t.Fatalf("b = %#v err = %v", b, err)
	}
	if list := mustList(t); len(list) != 2 {
		t.Fatalf("list = %#v", list)
	}
}

func TestEmptyViewerSameCookieIsOneProfile(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	login(t, "", "same-cookie")
	first, _ := SaveActive("")
	login(t, "", "same-cookie")
	second, err := SaveActive("")
	if err != nil || second.ID != first.ID || !second.AlreadySaved {
		t.Fatalf("second = %#v err = %v", second, err)
	}
	if list := mustList(t); len(list) != 1 {
		t.Fatalf("list = %#v", list)
	}
	login(t, "", "other-cookie")
	if third, _ := SaveActive(""); third.ID == first.ID {
		t.Fatal("different cookie without a viewer must be a new profile")
	}
}

func TestDedupeLabelRules(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	login(t, "viewer-a", "c1")
	first, _ := SaveActive("Work")
	login(t, "viewer-a", "c2")
	kept, _ := EnsureActive("")
	if kept.ID != first.ID || kept.Label != "Work" {
		t.Fatalf("kept = %#v", kept)
	}
	login(t, "viewer-a", "c3")
	renamed, _ := EnsureActive("Home")
	if renamed.ID != first.ID || renamed.Label != "Home" || !renamed.AlreadySaved {
		t.Fatalf("renamed = %#v", renamed)
	}
	if list := mustList(t); len(list) != 1 || list[0].Label != "Home" {
		t.Fatalf("list = %#v", list)
	}
}

func TestEnsureActiveIsIdempotent(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	login(t, "viewer-a", "c1")
	first, err := EnsureActive("Work")
	if err != nil || first.AlreadySaved {
		t.Fatalf("first = %#v err = %v", first, err)
	}
	again, err := EnsureActive("")
	if err != nil || again.ID != first.ID || !again.AlreadySaved || again.Label != "Work" {
		t.Fatalf("again = %#v err = %v", again, err)
	}
	if list := mustList(t); len(list) != 1 {
		t.Fatalf("list = %#v", list)
	}
}

func TestLegacyIndexEntryIsMatchedLazily(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	login(t, "viewer-a", "c1")
	first, _ := SaveActive("Old")
	// Strip the identity fields as an older version would have written them.
	idx, _ := loadIndex()
	idx.Accounts[0].ViewerID, idx.Accounts[0].CookieHash = "", ""
	if err := saveIndex(idx); err != nil {
		t.Fatal(err)
	}
	login(t, "viewer-a", "c9")
	second, err := SaveActive("")
	if err != nil || second.ID != first.ID || !second.AlreadySaved || second.Label != "Old" {
		t.Fatalf("second = %#v err = %v", second, err)
	}
	idx, _ = loadIndex()
	if len(idx.Accounts) != 1 || idx.Accounts[0].ViewerID != "viewer-a" || idx.Accounts[0].AlreadySaved {
		t.Fatalf("index not migrated cleanly: %#v", idx.Accounts)
	}
}

func TestRemoveDedupedProfile(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	login(t, "viewer-a", "c1")
	first, _ := SaveActive("")
	login(t, "viewer-a", "c2")
	second, _ := SaveActive("")
	if second.ID != first.ID {
		t.Fatal("expected dedupe")
	}
	info, wasCurrent, err := Remove(first.ID)
	if err != nil || !wasCurrent || info.ID != first.ID {
		t.Fatalf("remove: %#v %v %v", info, wasCurrent, err)
	}
	if list := mustList(t); len(list) != 0 {
		t.Fatalf("list = %#v", list)
	}
	if _, err := os.Stat(profilePath(first.ID)); !os.IsNotExist(err) {
		t.Fatalf("profile still present: %v", err)
	}
}

func TestSwitchRefusesCorruptProfileAndKeepsActiveSession(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	one := saveAccount(t, "one", "A one")
	two := saveAccount(t, "two", "B two")
	if _, err := Switch(one.ID); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(accountsDir(), two.ID+".json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Switch(two.ID); err == nil {
		t.Fatal("switching to a corrupt profile succeeded")
	}
	active, err := state.Load()
	if err != nil || active.Cookies["hatch_sess"] != "one" {
		t.Fatalf("active session was damaged: %#v err=%v", active, err)
	}
}

func TestRemoveCurrentSkipsCorruptReplacement(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	one := saveAccount(t, "one", "A one")
	two := saveAccount(t, "two", "B two")
	three := saveAccount(t, "three", "C three")
	if _, err := Switch(one.ID); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(accountsDir(), two.ID+".json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, wasCurrent, err := Remove(one.ID); err != nil || !wasCurrent {
		t.Fatalf("remove: wasCurrent=%v err=%v", wasCurrent, err)
	}
	active, err := state.Load()
	if err != nil || active.Cookies["hatch_sess"] != "three" {
		t.Fatalf("active = %#v err = %v", active, err)
	}
	if idx, err := loadIndex(); err != nil || idx.Current != three.ID {
		t.Fatalf("index = %#v err = %v", idx, err)
	}
}

func TestProfilesLoadsUsableAccountsOnly(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	one := saveAccount(t, "one", "A one")
	two := saveAccount(t, "two", "B two")
	saveAccount(t, "three", "C three")
	if err := os.WriteFile(filepath.Join(accountsDir(), two.ID+".json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	profiles, err := Profiles()
	if err != nil {
		t.Fatal(err)
	}
	cookies := map[string]bool{}
	for _, p := range profiles {
		cookies[p.State.Cookies["hatch_sess"]] = true
	}
	if len(profiles) != 2 || !cookies["one"] || !cookies["three"] {
		t.Fatalf("profiles = %d %v (one=%s)", len(profiles), cookies, one.ID)
	}
}
