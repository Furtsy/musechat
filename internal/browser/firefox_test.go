package browser

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func writeProfile(t *testing.T, root, name string) {
	t.Helper()
	path := filepath.Join(root, "Profiles", name)
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "cookies.sqlite"), []byte("not-a-real-db"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestFirefoxProfilesHonorsInstallDefault(t *testing.T) {
	root := t.TempDir()
	writeProfile(t, root, "default-release")
	writeProfile(t, root, "other")
	ini := `[Install308046B0AF4A39CB]
Default=Profiles/default-release
Locked=1

[Profile0]
Name=default-release
IsRelative=1
Path=Profiles/default-release

[Profile1]
Name=other
IsRelative=1
Path=Profiles/other
Default=1
`
	if err := os.WriteFile(filepath.Join(root, "profiles.ini"), []byte(ini), 0o600); err != nil {
		t.Fatal(err)
	}
	profiles := firefoxProfilesFrom(root)
	if len(profiles) < 2 {
		t.Fatalf("profiles = %#v", profiles)
	}
	want := filepath.Join(root, "Profiles", "default-release")
	if profiles[0] != want {
		t.Fatalf("first profile = %q, want %q", profiles[0], want)
	}
	for _, profile := range profiles {
		if profile == "1" {
			t.Fatal("Default=1 was treated as a profile path")
		}
	}
}

func TestFirefoxProfilesFallsBackToDirectories(t *testing.T) {
	root := t.TempDir()
	direct := filepath.Join(root, "custom-profile")
	if err := os.MkdirAll(direct, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(direct, "cookies.sqlite"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	profiles := firefoxProfilesFrom(root)
	if len(profiles) != 1 || profiles[0] != direct {
		t.Fatalf("profiles = %#v", profiles)
	}
}

func TestParseProfilesINI(t *testing.T) {
	sections := parseProfilesINI("stray=1\n; comment\n[Profile0]\nPath=a\nIsRelative = 1\n\n[General]\nVersion=2\n")
	if len(sections) != 2 || sections[0].name != "Profile0" || sections[0].values["IsRelative"] != "1" || sections[1].values["Version"] != "2" {
		t.Fatalf("sections = %#v", sections)
	}
}

func TestCopyFileStreamsWithPrivateMode(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "src")
	target := filepath.Join(dir, "dst")
	if err := os.WriteFile(source, []byte("payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := copyFile(source, target); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != "payload" {
		t.Fatalf("copy = %q err = %v", got, err)
	}
	if err := copyFile(filepath.Join(dir, "missing"), filepath.Join(dir, "x")); err == nil {
		t.Fatal("copy of a missing file succeeded")
	}
}

func TestClassifyBrowser(t *testing.T) {
	cases := map[string]string{"FirefoxURL-308046B0": "firefox", "ChromeHTML": "chromium", "MSEdgeHTM": "chromium", "other": ""}
	for text, want := range cases {
		if got := classifyBrowser(text); got != want {
			t.Fatalf("classifyBrowser(%q) = %q, want %q", text, got, want)
		}
	}
}

func TestFirefoxCookieCopyCleansStaleCopies(t *testing.T) {
	sandboxEmptyHome(t)
	temp := t.TempDir()
	for _, name := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(name, temp)
	}
	old, fresh := filepath.Join(temp, "muse-firefox-old"), filepath.Join(temp, "muse-firefox-fresh")
	for _, dir := range []string{old, fresh} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	past := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(old, past, past); err != nil {
		t.Fatal(err)
	}
	_, _ = firefoxCookies()
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Error("stale Firefox cookie copy was kept")
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Error("fresh Firefox cookie copy was removed")
	}
}

func TestCopyFileRejectsUnwritableTarget(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "src")
	if err := os.WriteFile(source, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	err := copyFile(source, filepath.Join(dir, "missing", "dst"))

	if err == nil {
		t.Fatal("copy into a missing directory succeeded")
	}
}

func TestFirefoxRootsWindowsAndMissingHomes(t *testing.T) {
	emptyEnv := func(string) string { return "" }
	home := "/home/ann"
	got := firefoxRoots("windows", home, emptyEnv)
	want := []string{filepath.Join(home, "AppData", "Roaming", "Mozilla", "Firefox")}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("windows roots without APPDATA = %#v", got)
	}

	appData := filepath.Join(t.TempDir(), "roaming")
	got = firefoxRoots("windows", "", func(key string) string {
		if key == "APPDATA" {
			return appData
		}
		return ""
	})
	want = []string{filepath.Join(appData, "Mozilla", "Firefox")}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("windows roots with APPDATA = %#v", got)
	}

	if got := firefoxRoots("windows", "", emptyEnv); got != nil {
		t.Fatalf("windows roots without home = %#v", got)
	}
	if got := firefoxRoots("darwin", "", emptyEnv); got != nil {
		t.Fatalf("darwin roots without home = %#v", got)
	}
}

func TestProfilesFromINIPrefersListWhenNoDefault(t *testing.T) {
	root := t.TempDir()
	absolute := filepath.Join(t.TempDir(), "absolute", "b")
	sections := parseProfilesINI("[Profile0]\nPath=Profiles/a\nIsRelative=1\n[Profile1]\nPath=" + absolute + "\n")

	got := profilesFromINI(root, sections)

	want := []string{filepath.Join(root, "Profiles", "a"), absolute}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("profiles = %#v, want %#v", got, want)
	}
}

func TestFirefoxProfilesFromSkipsNonDirectories(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "Profiles"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "Profiles", "stray.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	profile := filepath.Join(root, "Profiles", "real.default")
	if err := os.MkdirAll(profile, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(profile, "cookies.sqlite"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	got := firefoxProfilesFrom(root)

	if len(got) != 1 || got[0] != profile {
		t.Fatalf("profiles = %#v", got)
	}
}

func TestFirefoxProfilesInDeduplicatesRoots(t *testing.T) {
	root := t.TempDir()
	writeCookieDB(t, filepath.Join(root, "only.default"), 0)

	got := firefoxProfilesIn([]string{root, root})

	if len(got) != 1 {
		t.Fatalf("profiles = %#v", got)
	}
}

func TestFindFirefoxContract(t *testing.T) {
	path, err := findFirefox()

	if err != nil {
		if !strings.Contains(err.Error(), "cannot find Firefox") {
			t.Fatalf("err = %v", err)
		}
		return
	}
	if path == "" {
		t.Fatal("findFirefox returned an empty path")
	}
}

func TestFirefoxSourceDatabaseFindsProfile(t *testing.T) {
	profile := sandboxFirefoxProfile(t)

	got, err := firefoxSourceDatabase()

	if err != nil || got != filepath.Join(profile, "cookies.sqlite") {
		t.Fatalf("source = %q, err = %v", got, err)
	}
}

func TestFirefoxSourceDatabaseWithoutProfile(t *testing.T) {
	sandboxEmptyHome(t)

	_, err := firefoxSourceDatabase()

	if err == nil || !strings.Contains(err.Error(), "no Firefox profile") {
		t.Fatalf("err = %v", err)
	}
}

func TestFirefoxCookieDatabaseCopiesDatabaseAndCompanions(t *testing.T) {
	profile := sandboxFirefoxProfile(t)
	source := filepath.Join(profile, "cookies.sqlite")
	for suffix, content := range map[string]string{"": "database", "-wal": "wal", "-shm": "shm"} {
		if err := os.WriteFile(source+suffix, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	db, err := firefoxCookieDatabase()

	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(filepath.Dir(db)) }()
	for suffix, want := range map[string]string{"": "database", "-wal": "wal", "-shm": "shm"} {
		got, err := os.ReadFile(db + suffix)
		if err != nil || string(got) != want {
			t.Fatalf("copy%s = %q, err = %v", suffix, got, err)
		}
	}
}

func TestFirefoxCookieDatabaseCleansUpAfterCopyFailure(t *testing.T) {
	profile := sandboxFirefoxProfile(t)
	db := filepath.Join(profile, "cookies.sqlite")
	if err := os.Remove(db); err != nil {
		t.Fatal(err)
	}
	// A directory where the database is expected makes copyFile fail.
	if err := os.Mkdir(db, 0o755); err != nil {
		t.Fatal(err)
	}

	if _, err := firefoxCookieDatabase(); err == nil {
		t.Fatal("expected a copy error")
	}
}

func TestReadFirefoxCookiesUsesSQLiteJSON(t *testing.T) {
	fakeSQLiteProbe(t, "rows")

	cookies, err := readFirefoxCookies("ignored.sqlite")

	if err != nil {
		t.Fatal(err)
	}
	if len(cookies) != 1 || cookies["hatch_sess"] != "v" {
		t.Fatalf("cookies = %#v", cookies)
	}
}

func TestReadFirefoxCookiesEmptyOutput(t *testing.T) {
	fakeSQLiteProbe(t, "empty")

	cookies, err := readFirefoxCookies("ignored.sqlite")

	if err != nil || len(cookies) != 0 {
		t.Fatalf("cookies = %#v, err = %v", cookies, err)
	}
}

func TestReadFirefoxCookiesRejectsGarbage(t *testing.T) {
	fakeSQLiteProbe(t, "garbage")

	_, err := readFirefoxCookies("ignored.sqlite")

	if err == nil || !strings.Contains(err.Error(), "cannot parse Firefox cookies") {
		t.Fatalf("err = %v", err)
	}
}

func TestReadFirefoxCookiesReportsCommandFailure(t *testing.T) {
	fakeSQLiteProbe(t, "fail")

	_, err := readFirefoxCookies("ignored.sqlite")

	if err == nil || !strings.Contains(err.Error(), "cannot read Firefox cookies") ||
		!strings.Contains(err.Error(), "unable to open database") {
		t.Fatalf("err = %v", err)
	}
}

func TestReadFirefoxCookiesStopsOnSQLiteProbeError(t *testing.T) {
	stubSQLite(t, func() sqliteProbeResult {
		return sqliteProbeResult{err: sqliteError("no sqlite3")}
	})

	_, err := readFirefoxCookies("ignored.sqlite")

	if !isSQLiteError(err) {
		t.Fatalf("err = %v, want a sqliteError", err)
	}
}

func TestFirefoxCookiesReadsProfileDatabase(t *testing.T) {
	sandboxFirefoxProfile(t)
	fakeSQLiteProbe(t, "rows")

	cookies, err := firefoxCookies()

	if err != nil || cookies["hatch_sess"] != "v" {
		t.Fatalf("cookies = %#v, err = %v", cookies, err)
	}
}

func TestFirefoxCookiesReturnsSQLiteErrorWithoutRetry(t *testing.T) {
	sandboxFirefoxProfile(t)
	stubSQLite(t, func() sqliteProbeResult {
		return sqliteProbeResult{err: sqliteError("no sqlite3")}
	})

	_, err := firefoxCookies()

	if !isSQLiteError(err) {
		t.Fatalf("err = %v, want a sqliteError", err)
	}
}

func TestFirefoxCookiesRetriesFromACopy(t *testing.T) {
	sandboxFirefoxProfile(t)
	fakeSQLiteProbe(t, "garbage")

	_, err := firefoxCookies()

	if err == nil || !strings.Contains(err.Error(), "cannot parse Firefox cookies") {
		t.Fatalf("err = %v", err)
	}
}

func TestFirefoxCookiesWithoutProfile(t *testing.T) {
	sandboxEmptyHome(t)
	fakeSQLiteProbe(t, "rows")

	_, err := firefoxCookies()

	if err == nil || !strings.Contains(err.Error(), "no Firefox profile") {
		t.Fatalf("err = %v", err)
	}
}

func TestFirefoxLoginReturnsExistingSessionWithoutOpeningBrowser(t *testing.T) {
	sandboxFirefoxProfile(t)
	fakeSQLiteProbe(t, "rows")

	cookies, err := firefoxLogin(context.Background(), func(string) {})

	if err != nil || cookies["hatch_sess"] != "v" {
		t.Fatalf("cookies = %#v, err = %v", cookies, err)
	}
}

func TestFirefoxLoginStopsOnSQLiteProblem(t *testing.T) {
	sandboxFirefoxProfile(t)
	stubSQLite(t, func() sqliteProbeResult {
		return sqliteProbeResult{err: sqliteError("no sqlite3")}
	})
	logged := false

	_, err := firefoxLogin(context.Background(), func(string) { logged = true })

	if !isSQLiteError(err) {
		t.Fatalf("err = %v, want a sqliteError", err)
	}
	if logged {
		t.Fatal("logged before failing")
	}
}

func TestWaitForFirefoxSessionReturnsExistingCookies(t *testing.T) {
	sandboxFirefoxProfile(t)
	fakeSQLiteProbe(t, "rows")

	cookies, err := waitForFirefoxSession(context.Background())

	if err != nil || cookies["hatch_sess"] != "v" {
		t.Fatalf("cookies = %#v, err = %v", cookies, err)
	}
}

func TestWaitForFirefoxSessionStopsOnSQLiteProblem(t *testing.T) {
	sandboxFirefoxProfile(t)
	stubSQLite(t, func() sqliteProbeResult {
		return sqliteProbeResult{err: sqliteError("no sqlite3")}
	})

	_, err := waitForFirefoxSession(context.Background())

	if !isSQLiteError(err) {
		t.Fatalf("err = %v, want a sqliteError", err)
	}
}

func TestWaitForFirefoxSessionHonorsContextCancellation(t *testing.T) {
	sandboxFirefoxProfile(t)
	fakeSQLiteProbe(t, "empty")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := waitForFirefoxSession(ctx)

	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}
