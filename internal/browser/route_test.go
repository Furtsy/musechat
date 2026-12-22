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

func writeCookieDB(t *testing.T, profile string, age time.Duration) {
	t.Helper()
	if err := os.MkdirAll(profile, 0o755); err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(profile, "cookies.sqlite")
	if err := os.WriteFile(db, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	when := time.Now().Add(-age)
	if err := os.Chtimes(db, when, when); err != nil {
		t.Fatal(err)
	}
}

func TestFirefoxRootsCoverEveryLinuxLocation(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	got := firefoxRoots("linux", home, func(string) string { return "" })
	want := []string{
		filepath.Join(home, ".mozilla", "firefox"),
		filepath.Join(home, "snap", "firefox", "common", ".mozilla", "firefox"),
		filepath.Join(home, ".var", "app", "org.mozilla.firefox", ".mozilla", "firefox"),
		filepath.Join(home, ".config", "mozilla", "firefox"),
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("roots = %#v", got)
	}
	xdg := filepath.Join(t.TempDir(), "xdg")
	got = firefoxRoots("linux", home, func(key string) string {
		if key == "XDG_CONFIG_HOME" {
			return xdg
		}
		return ""
	})
	if got[3] != filepath.Join(xdg, "mozilla", "firefox") {
		t.Fatalf("XDG root = %q", got[3])
	}
	if got := firefoxRoots("darwin", home, func(string) string { return "" }); len(got) != 1 ||
		got[0] != filepath.Join(home, "Library", "Application Support", "Firefox") {
		t.Fatalf("darwin roots = %#v", got)
	}
	if got := firefoxRoots("linux", "", func(string) string { return "" }); got != nil {
		t.Fatalf("roots without home = %#v", got)
	}
}

func TestFirefoxProfilesInPicksNewestCookieDatabase(t *testing.T) {
	base := t.TempDir()
	classic := filepath.Join(base, "classic")
	snap := filepath.Join(base, "snap")
	flatpak := filepath.Join(base, "flatpak")
	writeCookieDB(t, filepath.Join(classic, "old.default"), 72*time.Hour)
	writeCookieDB(t, filepath.Join(snap, "mid.default"), 24*time.Hour)
	writeCookieDB(t, filepath.Join(flatpak, "new.default"), time.Hour)
	profiles := firefoxProfilesIn([]string{classic, snap, flatpak, filepath.Join(base, "missing")})
	if len(profiles) != 3 || profiles[0] != filepath.Join(flatpak, "new.default") || profiles[2] != filepath.Join(classic, "old.default") {
		t.Fatalf("profiles = %#v", profiles)
	}
}

func TestFirefoxProfilesInCountsWAL(t *testing.T) {
	base := t.TempDir()
	stale := filepath.Join(base, "a", "stale.default")
	active := filepath.Join(base, "b", "active.default")
	writeCookieDB(t, stale, 2*time.Hour)
	writeCookieDB(t, active, 48*time.Hour)
	if err := os.WriteFile(filepath.Join(active, "cookies.sqlite-wal"), []byte("w"), 0o600); err != nil {
		t.Fatal(err)
	}
	profiles := firefoxProfilesIn([]string{filepath.Join(base, "a"), filepath.Join(base, "b")})
	if len(profiles) != 2 || profiles[0] != active {
		t.Fatalf("profiles = %#v", profiles)
	}
}

func TestFirefoxProfilesInSkipsProfilesWithoutCookies(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "Profiles", "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	ini := "[Profile0]\nPath=Profiles/empty\nIsRelative=1\nDefault=1\n"
	if err := os.WriteFile(filepath.Join(root, "profiles.ini"), []byte(ini), 0o600); err != nil {
		t.Fatal(err)
	}
	if profiles := firefoxProfilesIn([]string{root}); len(profiles) != 0 {
		t.Fatalf("profiles = %#v", profiles)
	}
}

func TestParseSQLiteVersion(t *testing.T) {
	cases := map[string][3]int{
		"3.45.1 2024-01-30 16:01:20 abc (64-bit)\n": {3, 45, 1},
		"3.33.0 2020-08-14":                         {3, 33, 0},
		"3.7":                                       {3, 7, 0},
	}
	for text, want := range cases {
		if got, ok := parseSQLiteVersion(text); !ok || got != want {
			t.Errorf("parseSQLiteVersion(%q) = %v, %v", text, got, ok)
		}
	}
	for _, text := range []string{"", "abc", "3", "x.y.z"} {
		if _, ok := parseSQLiteVersion(text); ok {
			t.Errorf("parseSQLiteVersion(%q) succeeded", text)
		}
	}
}

func TestCheckSQLite(t *testing.T) {
	found := func(string) (string, error) { return "/usr/bin/sqlite3", nil }
	version := func(text string) func(string) (string, error) {
		return func(string) (string, error) { return text, nil }
	}
	if path, err := checkSQLite(found, version("3.40.1 2022")); err != nil || path != "/usr/bin/sqlite3" {
		t.Fatalf("modern: %q %v", path, err)
	}
	if _, err := checkSQLite(found, version("3.33.0 2020")); err != nil {
		t.Fatalf("minimum: %v", err)
	}
	_, err := checkSQLite(found, version("3.22.0 2018"))
	if err == nil || !isSQLiteError(err) || !strings.Contains(err.Error(), "too old") || !strings.Contains(err.Error(), "3.33.0") {
		t.Fatalf("old: %v", err)
	}
	_, err = checkSQLite(func(string) (string, error) { return "", errors.New("not found") }, version(""))
	if err == nil || !isSQLiteError(err) || !strings.Contains(err.Error(), "install sqlite3") {
		t.Fatalf("missing: %v", err)
	}
	if _, err := checkSQLite(found, version("garbage")); err == nil {
		t.Fatal("unreadable version accepted")
	}
	if _, err := checkSQLite(found, func(string) (string, error) { return "", errors.New("boom") }); err == nil {
		t.Fatal("failing version command accepted")
	}
}

func TestParseFirefoxCookiesEmptyOutputMeansNoCookies(t *testing.T) {
	for _, out := range []string{"", "\n", "  \r\n"} {
		cookies, err := parseFirefoxCookies([]byte(out))
		if err != nil || len(cookies) != 0 {
			t.Fatalf("parse(%q) = %v, %v", out, cookies, err)
		}
	}
	cookies, err := parseFirefoxCookies([]byte(`[{"name":"hatch_sess","value":"v","domain":".muse.ai"}]`))
	if err != nil || cookies["hatch_sess"] != "v" {
		t.Fatalf("rows = %v, %v", cookies, err)
	}
	if _, err := parseFirefoxCookies([]byte("not json")); err == nil {
		t.Fatal("garbage accepted")
	}
}

func TestChooseRoute(t *testing.T) {
	missing := sqliteError("sqlite3 missing")
	cases := []struct {
		name       string
		def        string
		profile    bool
		chromium   bool
		sqliteErr  error
		wantKind   string
		wantNotice bool
		wantErr    bool
	}{
		{"firefox default with sqlite", "firefox", true, true, nil, "firefox", false, false},
		{"firefox default without sqlite falls back", "firefox", true, true, missing, "chromium", true, false},
		{"firefox default without sqlite or chromium", "firefox", true, false, missing, "", false, true},
		{"chromium default", "chromium", true, true, nil, "chromium", false, false},
		{"profile alone does not make firefox default", "", true, true, nil, "chromium", false, false},
		{"unknown default, only firefox", "", true, false, nil, "firefox", false, false},
		{"unknown default, only firefox without sqlite", "", true, false, missing, "", false, true},
		{"unknown default, nothing", "", false, false, nil, "chromium", false, false},
		{"safari with chromium", "safari", true, true, nil, "chromium", true, false},
		{"safari with only firefox", "safari", true, false, nil, "firefox", true, false},
		{"safari with nothing usable", "safari", false, false, nil, "", false, true},
		{"safari with firefox but no sqlite", "safari", true, false, missing, "", false, true},
	}
	for _, tc := range cases {
		got, err := chooseRoute(tc.def, tc.profile, tc.chromium, tc.sqliteErr)
		if (err != nil) != tc.wantErr || got.kind != tc.wantKind || (got.notice != "") != tc.wantNotice {
			t.Errorf("%s: route = %+v, err = %v", tc.name, got, err)
		}
	}
	if _, err := chooseRoute("safari", false, false, nil); err == nil || !strings.Contains(err.Error(), "Safari") {
		t.Fatalf("safari message: %v", err)
	}
	if _, err := chooseRoute("firefox", true, false, missing); err == nil || !strings.Contains(err.Error(), "sqlite3") {
		t.Fatalf("sqlite message: %v", err)
	}
}

func TestDarwinDefaultBrowser(t *testing.T) {
	plist := func(handlers string) outputFunc {
		return func(name string, args ...string) ([]byte, error) {
			if name != "plutil" || len(args) != 5 || args[0] != "-convert" || args[1] != "json" || args[2] != "-o" || args[3] != "-" ||
				!strings.HasSuffix(filepath.ToSlash(args[4]), "Library/Preferences/com.apple.LaunchServices/com.apple.launchservices.secure.plist") {
				t.Errorf("plutil called as %s %v", name, args)
			}
			return []byte(`{"LSHandlers":[` + handlers + `]}`), nil
		}
	}
	cases := []struct {
		name, handlers, want string
	}{
		{"chrome", `{"LSHandlerRoleAll":"com.apple.mail","LSHandlerURLScheme":"mailto"},{"LSHandlerRoleAll":"com.google.chrome","LSHandlerURLScheme":"https"}`, "chrome"},
		{"firefox", `{"LSHandlerRoleAll":"org.mozilla.firefox","LSHandlerURLScheme":"https"}`, "firefox"},
		{"brave", `{"LSHandlerRoleAll":"com.brave.Browser","LSHandlerURLScheme":"https"}`, "chromium"},
		{"edge", `{"LSHandlerRoleAll":"com.microsoft.edgemac","LSHandlerURLScheme":"https"}`, "chromium"},
		{"safari", `{"LSHandlerRoleAll":"com.apple.Safari","LSHandlerURLScheme":"https"}`, "safari"},
		{"http only", `{"LSHandlerRoleAll":"org.mozilla.firefox","LSHandlerURLScheme":"http"}`, "firefox"},
		{"no web handler means Safari", `{"LSHandlerRoleAll":"com.apple.mail","LSHandlerURLScheme":"mailto"}`, "safari"},
	}
	for _, tc := range cases {
		text := darwinDefaultBrowser(plist(tc.handlers), "/Users/ann")
		got := classifyBrowser(text)
		if tc.name == "chrome" {
			if got != "chromium" || chromiumFamily(text) != "chrome" {
				t.Errorf("%s: text %q class %q family %q", tc.name, text, got, chromiumFamily(text))
			}
			continue
		}
		if got != tc.want {
			t.Errorf("%s: text %q class %q, want %q", tc.name, text, got, tc.want)
		}
	}
	failing := func(string, ...string) ([]byte, error) { return nil, errors.New("no plutil") }
	if got := darwinDefaultBrowser(failing, "/Users/ann"); got != "" {
		t.Fatalf("plutil failure = %q", got)
	}
	bad := func(string, ...string) ([]byte, error) { return []byte("not json"), nil }
	if got := darwinDefaultBrowser(bad, "/Users/ann"); got != "" {
		t.Fatalf("bad json = %q", got)
	}
	if got := darwinDefaultBrowser(failing, ""); got != "" {
		t.Fatalf("no home = %q", got)
	}
}

func TestDarwinBundleIDsMapToFamilies(t *testing.T) {
	cases := map[string]string{
		"com.google.chrome": "chrome", "com.microsoft.edgemac": "edge", "com.brave.browser": "brave",
		"com.vivaldi.vivaldi": "vivaldi", "com.operasoftware.opera": "opera", "org.chromium.chromium": "chromium",
	}
	for id, want := range cases {
		if got := chromiumFamily(id); got != want {
			t.Errorf("chromiumFamily(%q) = %q, want %q", id, got, want)
		}
	}
	if classifyBrowser("org.mozilla.firefox") != "firefox" || classifyBrowser("com.apple.safari") != "safari" {
		t.Fatal("firefox or safari bundle id not classified")
	}
}

func TestFirefoxLaunchOnDarwinHandsOffThroughOpen(t *testing.T) {
	name, args := firefoxLaunch("darwin", "/Applications/Firefox.app/Contents/MacOS/firefox", "https://muse.ai/")
	if name != "open" || !reflect.DeepEqual(args, []string{"-a", "/Applications/Firefox.app", "https://muse.ai/"}) {
		t.Fatalf("darwin launch = %s %v", name, args)
	}
	name, args = firefoxLaunch("linux", "/usr/bin/firefox", "https://muse.ai/")
	if name != "/usr/bin/firefox" || !reflect.DeepEqual(args, []string{"https://muse.ai/"}) {
		t.Fatalf("linux launch = %s %v", name, args)
	}
}

func TestCleanStaleProfiles(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	old := filepath.Join(dir, "muse-browser-old")
	fresh := filepath.Join(dir, "muse-browser-fresh")
	other := filepath.Join(dir, "unrelated-old")
	for _, path := range []string{old, fresh, other} {
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	past := now.Add(-2 * time.Hour)
	for _, path := range []string{old, other} {
		if err := os.Chtimes(path, past, past); err != nil {
			t.Fatal(err)
		}
	}
	cleanStaleProfiles(dir, time.Hour, now)
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatal("stale profile was kept")
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Fatal("fresh profile was removed")
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatal("unrelated directory was removed")
	}
	cleanStaleProfiles(filepath.Join(dir, "missing"), time.Hour, now)
}

func TestProfileBaseLivesUnderStateDir(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "state")
	t.Setenv("MUSE_STATE_DIR", stateDir)
	profile, err := newProfileDir()
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(profile) != filepath.Join(stateDir, "browser") {
		t.Fatalf("profile = %q, want it under %s", profile, filepath.Join(stateDir, "browser"))
	}
	if !strings.HasPrefix(filepath.Base(profile), profilePrefix) {
		t.Fatalf("profile name = %q", filepath.Base(profile))
	}
}

func TestShutdownSignalsIncludeTermAndHup(t *testing.T) {
	names := map[string]bool{}
	for _, sig := range ShutdownSignals {
		names[sig.String()] = true
	}
	for _, want := range []string{"interrupt", "terminated", "hangup"} {
		if !names[want] {
			t.Errorf("ShutdownSignals misses %q: %v", want, ShutdownSignals)
		}
	}
	ctx, stop := NotifyContext(context.Background())
	stop()
	<-ctx.Done()
}
