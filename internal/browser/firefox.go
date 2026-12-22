// Firefox support reads the profile's cookies.sqlite. Firefox stores cookie
// values in plain SQLite, so no browser automation or keychain access is
// required. The database is copied first so a running Firefox WAL does not
// block the CLI.
package browser

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const sqliteTimeout = 15 * time.Second

// minSQLite is the first sqlite3 release whose shell accepts -json.
var minSQLite = [3]int{3, 33, 0}

const sqliteInstallHint = "install sqlite3 (apt install sqlite3 | brew install sqlite | winget install SQLite.SQLite) or use --cookie-stdin"

// sqliteError reports that the sqlite3 command cannot read Firefox cookies.
// Retrying cannot help, so callers stop polling when they see it.
type sqliteError string

func (e sqliteError) Error() string { return string(e) }

func isSQLiteError(err error) bool {
	var target sqliteError
	return errors.As(err, &target)
}

// parseSQLiteVersion reads "3.45.1 2024-01-30 ..." as {3, 45, 1}.
func parseSQLiteVersion(text string) ([3]int, bool) {
	var version [3]int
	fields := strings.Fields(text)
	if len(fields) == 0 {
		return version, false
	}
	parts := strings.Split(fields[0], ".")
	if len(parts) < 2 {
		return version, false
	}
	for index := 0; index < len(parts) && index < 3; index++ {
		number, err := strconv.Atoi(parts[index])
		if err != nil {
			return version, false
		}
		version[index] = number
	}
	return version, true
}

// checkSQLite finds sqlite3 and confirms its version supports -json. Both the
// lookup and the version query are injected so tests need no real sqlite3.
func checkSQLite(lookPath func(string) (string, error), versionOf func(path string) (string, error)) (string, error) {
	path, err := lookPath("sqlite3")
	if err != nil {
		return "", sqliteError("the sqlite3 command was not found; " + sqliteInstallHint)
	}
	text, err := versionOf(path)
	if err != nil {
		return "", sqliteError(fmt.Sprintf("sqlite3 did not report a version (%v); %s", err, sqliteInstallHint))
	}
	version, ok := parseSQLiteVersion(text)
	if !ok {
		return "", sqliteError(fmt.Sprintf("sqlite3 reported an unreadable version %q; %s", strings.TrimSpace(text), sqliteInstallHint))
	}
	for index := range version {
		if version[index] > minSQLite[index] {
			return path, nil
		}
		if version[index] < minSQLite[index] {
			return "", sqliteError(fmt.Sprintf("sqlite3 %d.%d.%d is too old for Firefox cookie reading (needs %d.%d.%d or newer for -json); upgrade sqlite3 or use --cookie-stdin",
				version[0], version[1], version[2], minSQLite[0], minSQLite[1], minSQLite[2]))
		}
	}
	return path, nil
}

func sqliteVersionOf(path string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), sqliteTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, path, "-version").Output()
	return string(out), err
}

type sqliteProbeResult struct {
	path string
	err  error
}

// probeSQLite runs the sqlite3 preflight once per process.
var probeSQLite = sync.OnceValue(func() sqliteProbeResult {
	path, err := checkSQLite(exec.LookPath, sqliteVersionOf)
	return sqliteProbeResult{path, err}
})

// classifyBrowser maps a default-browser registry, xdg-settings or LaunchServices
// answer to "firefox", "safari" or "chromium", or "" when it is not recognised.
func classifyBrowser(text string) string {
	lower := strings.ToLower(text)
	if strings.Contains(lower, "firefox") {
		return "firefox"
	}
	if strings.Contains(lower, "safari") {
		return "safari"
	}
	if chromiumFamily(text) != "" {
		return "chromium"
	}
	return ""
}

// chromiumFamily names the Chromium-based browser in a default-browser answer
// ("chrome", "edge", "brave", "vivaldi", "opera" or "chromium"), or "".
func chromiumFamily(text string) string {
	text = strings.ToLower(text)
	for _, family := range []string{"brave", "edge", "vivaldi", "opera", "chromium", "chrome"} {
		if strings.Contains(text, family) {
			return family
		}
	}
	return ""
}

// outputFunc runs a command and returns its stdout. Tests inject a fake.
type outputFunc func(name string, args ...string) ([]byte, error)

func runOutput(name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), sqliteTimeout)
	defer cancel()
	return exec.CommandContext(ctx, name, args...).Output()
}

// launchServicesPlist is the per-user LaunchServices preferences file, which
// records the default handler of the https scheme.
func launchServicesPlist(home string) string {
	return filepath.Join(home, "Library", "Preferences", "com.apple.LaunchServices", "com.apple.launchservices.secure.plist")
}

// darwinDefaultBrowser returns the bundle id that handles https, "" when the
// plist cannot be read, and Safari's id when the plist names no https handler
// (macOS then uses Safari). The Firefox profile on disk is never consulted.
func darwinDefaultBrowser(run outputFunc, home string) string {
	if home == "" {
		return ""
	}
	out, err := run("plutil", "-convert", "json", "-o", "-", launchServicesPlist(home))
	if err != nil {
		return ""
	}
	var plist struct {
		Handlers []struct {
			Scheme string `json:"LSHandlerURLScheme"`
			Role   string `json:"LSHandlerRoleAll"`
		} `json:"LSHandlers"`
	}
	if json.Unmarshal(out, &plist) != nil {
		return ""
	}
	fallback := ""
	for _, handler := range plist.Handlers {
		switch {
		case handler.Scheme == "https" && handler.Role != "" && handler.Role != "-":
			return handler.Role
		case handler.Scheme == "http" && handler.Role != "" && handler.Role != "-":
			fallback = handler.Role
		}
	}
	if fallback != "" {
		return fallback
	}
	return "com.apple.safari"
}

// defaultBrowserText returns the raw default-browser answer from the OS.
func defaultBrowserText() string {
	switch runtime.GOOS {
	case "windows":
		out, err := runOutput("reg", "query",
			`HKCU\Software\Microsoft\Windows\Shell\Associations\UrlAssociations\https\UserChoice`,
			"/v", "ProgId")
		if err != nil {
			return ""
		}
		return string(out)
	case "linux":
		out, err := runOutput("xdg-settings", "get", "default-web-browser")
		if err != nil {
			return ""
		}
		return string(out)
	case "darwin":
		home, _ := os.UserHomeDir()
		return darwinDefaultBrowser(runOutput, home)
	default:
		return ""
	}
}

func defaultBrowser() string {
	return classifyBrowser(defaultBrowserText())
}

// defaultChromiumFamily is the default browser's family when it is
// Chromium-based, otherwise "".
func defaultChromiumFamily() string {
	return chromiumFamily(defaultBrowserText())
}

// firefoxRoots lists every directory a Firefox profile set can live in: the
// classic location, the Snap and Flatpak sandboxes and the XDG config path.
func firefoxRoots(goos, home string, getenv func(string) string) []string {
	switch goos {
	case "windows":
		appData := getenv("APPDATA")
		if appData == "" && home != "" {
			appData = filepath.Join(home, "AppData", "Roaming")
		}
		if appData == "" {
			return nil
		}
		return []string{filepath.Join(appData, "Mozilla", "Firefox")}
	case "darwin":
		if home == "" {
			return nil
		}
		return []string{filepath.Join(home, "Library", "Application Support", "Firefox")}
	default:
		if home == "" {
			return nil
		}
		config := getenv("XDG_CONFIG_HOME")
		if !filepath.IsAbs(config) {
			config = filepath.Join(home, ".config")
		}
		return []string{
			filepath.Join(home, ".mozilla", "firefox"),
			filepath.Join(home, "snap", "firefox", "common", ".mozilla", "firefox"),
			filepath.Join(home, ".var", "app", "org.mozilla.firefox", ".mozilla", "firefox"),
			filepath.Join(config, "mozilla", "firefox"),
		}
	}
}

func firefoxProfiles() []string {
	home, _ := os.UserHomeDir()
	return firefoxProfilesIn(firefoxRoots(runtime.GOOS, home, os.Getenv))
}

// cookieMTime is the newest modification time of a profile's cookie database.
// Firefox appends to the -wal file, so that counts too.
func cookieMTime(profile string) (time.Time, bool) {
	db := filepath.Join(profile, "cookies.sqlite")
	info, err := os.Stat(db)
	if err != nil {
		return time.Time{}, false
	}
	newest := info.ModTime()
	if wal, err := os.Stat(db + "-wal"); err == nil && wal.ModTime().After(newest) {
		newest = wal.ModTime()
	}
	return newest, true
}

// firefoxProfilesIn gathers the profiles of every root that have a cookie
// database and orders them newest first, so the profile in use wins.
func firefoxProfilesIn(roots []string) []string {
	type entry struct {
		path  string
		mtime time.Time
	}
	var found []entry
	seen := map[string]bool{}
	for _, root := range roots {
		for _, profile := range firefoxProfilesFrom(root) {
			if seen[profile] {
				continue
			}
			seen[profile] = true
			if mtime, ok := cookieMTime(profile); ok {
				found = append(found, entry{profile, mtime})
			}
		}
	}
	sort.SliceStable(found, func(i, j int) bool { return found[i].mtime.After(found[j].mtime) })
	profiles := make([]string, len(found))
	for index, item := range found {
		profiles[index] = item.path
	}
	return profiles
}

type iniSection struct {
	name   string
	values map[string]string
}

func parseProfilesINI(text string) []iniSection {
	var sections []iniSection
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, ";") || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			sections = append(sections, iniSection{name: line[1 : len(line)-1], values: map[string]string{}})
			continue
		}
		eq := strings.IndexByte(line, '=')
		if len(sections) == 0 || eq <= 0 {
			continue
		}
		sections[len(sections)-1].values[strings.TrimSpace(line[:eq])] = strings.TrimSpace(line[eq+1:])
	}
	return sections
}

// profilesFromINI lists the profile directories named in sections, the install
// default (or the profile marked Default=1) first.
func profilesFromINI(root string, sections []iniSection) []string {
	var profiles []string
	var installDefault, profileDefault string
	seen := map[string]bool{}
	for _, item := range sections {
		if strings.HasPrefix(item.name, "Install") && item.values["Default"] != "" {
			installDefault = item.values["Default"]
			if !filepath.IsAbs(installDefault) {
				installDefault = filepath.Join(root, installDefault)
			}
		}
		path := item.values["Path"]
		if path == "" {
			continue
		}
		resolved := path
		if !filepath.IsAbs(resolved) || item.values["IsRelative"] == "1" {
			resolved = filepath.Join(root, resolved)
		}
		if !seen[resolved] {
			profiles = append(profiles, resolved)
			seen[resolved] = true
		}
		if strings.HasPrefix(item.name, "Profile") && item.values["Default"] == "1" {
			profileDefault = resolved
		}
	}
	preferred := installDefault
	if preferred == "" {
		preferred = profileDefault
	}
	if preferred == "" {
		return profiles
	}
	ordered := []string{preferred}
	for _, profile := range profiles {
		if profile != preferred {
			ordered = append(ordered, profile)
		}
	}
	return ordered
}

func firefoxProfilesFrom(root string) []string {
	if data, err := os.ReadFile(filepath.Join(root, "profiles.ini")); err == nil {
		if profiles := profilesFromINI(root, parseProfilesINI(string(data))); len(profiles) > 0 {
			return profiles
		}
	}
	var profiles []string
	for _, base := range []string{filepath.Join(root, "Profiles"), root} {
		entries, _ := os.ReadDir(base)
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			path := filepath.Join(base, entry.Name())
			if _, err := os.Stat(filepath.Join(path, "cookies.sqlite")); err == nil {
				profiles = append(profiles, path)
			}
		}
	}
	return profiles
}

func firefoxProfileExists() bool {
	return len(firefoxProfiles()) > 0
}

// copyFile streams source into a new private file at target.
func copyFile(source, target string) error {
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func firefoxSourceDatabase() (string, error) {
	profiles := firefoxProfiles()
	if len(profiles) == 0 {
		return "", errors.New("no Firefox profile with a cookies.sqlite was found")
	}
	return filepath.Join(profiles[0], "cookies.sqlite"), nil
}

func firefoxCookieDatabase() (string, error) {
	source, err := firefoxSourceDatabase()
	if err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp("", firefoxCopyPrefix+"*")
	if err != nil {
		return "", err
	}
	target := filepath.Join(dir, "cookies.sqlite")
	if err := copyFile(source, target); err != nil {
		_ = os.RemoveAll(dir)
		return "", err
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		_ = copyFile(source+suffix, target+suffix)
	}
	return target, nil
}

// parseFirefoxCookies reads sqlite3 -json output. sqlite3 prints nothing at
// all when the query matches no rows, which means "no cookies", not bad JSON.
func parseFirefoxCookies(out []byte) (map[string]string, error) {
	if len(bytes.TrimSpace(out)) == 0 {
		return map[string]string{}, nil
	}
	var rows []cookie
	if err := json.Unmarshal(out, &rows); err != nil {
		return nil, fmt.Errorf("cannot parse Firefox cookies: %w", err)
	}
	return filterMuseCookies(rows), nil
}

func readFirefoxCookies(db string) (map[string]string, error) {
	probe := probeSQLite()
	if probe.err != nil {
		return nil, probe.err
	}
	ctx, cancel := context.WithTimeout(context.Background(), sqliteTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, probe.path,
		"-readonly", "-json", db,
		"SELECT name, value, host AS domain FROM moz_cookies WHERE host LIKE '%muse.ai';")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("cannot read Firefox cookies: %w (%s)", err, strings.TrimSpace(stderr.String()))
	}
	return parseFirefoxCookies(stdout.Bytes())
}

func firefoxCookies() (map[string]string, error) {
	cleanStaleProfiles(os.TempDir(), staleProfile, time.Now())
	source, err := firefoxSourceDatabase()
	if err != nil {
		return nil, err
	}
	cookies, err := readFirefoxCookies(source)
	if err == nil || isSQLiteError(err) {
		return cookies, err
	}
	// The live database may be locked by a running Firefox; read a copy.
	db, err := firefoxCookieDatabase()
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(filepath.Dir(db)) }()
	return readFirefoxCookies(db)
}

func findFirefox() (string, error) {
	var candidates []string
	switch runtime.GOOS {
	case "windows":
		candidates = []string{
			`C:\Program Files\Mozilla Firefox\firefox.exe`,
			`C:\Program Files (x86)\Mozilla Firefox\firefox.exe`,
		}
	case "darwin":
		candidates = []string{"/Applications/Firefox.app/Contents/MacOS/firefox"}
		if home, err := os.UserHomeDir(); err == nil {
			candidates = append(candidates, filepath.Join(home, "Applications", "Firefox.app", "Contents", "MacOS", "firefox"))
		}
	default:
		candidates = []string{"firefox", "firefox-esr"}
	}
	if path, ok := findCandidate(candidates); ok {
		return path, nil
	}
	return "", errors.New("cannot find Firefox")
}

// firefoxLaunch returns the command that opens url in Firefox. On macOS the
// binary inside the app bundle is not run directly: with Firefox already open
// that raises the "Firefox is already running" profile-lock dialog, while
// `open -a` hands the URL to the running instance.
func firefoxLaunch(goos, firefox, url string) (string, []string) {
	if goos == "darwin" {
		if end := strings.Index(firefox, ".app/"); end > 0 {
			return "open", []string{"-a", firefox[:end+len(".app")], url}
		}
	}
	return firefox, []string{url}
}

func firefoxLogin(ctx context.Context, log func(string)) (map[string]string, error) {
	if cookies, err := firefoxCookies(); err == nil && cookies["hatch_sess"] != "" {
		return cookies, nil
	} else if err != nil && isSQLiteError(err) {
		return nil, err
	}
	if err := openFirefox(); err != nil {
		return nil, err
	}
	log("Firefox opened. Sign in to muse.ai; waiting for the session...")
	return waitForFirefoxSession(ctx)
}

// openFirefox opens muse.ai in Firefox without waiting for it to exit.
func openFirefox() error {
	firefox, err := findFirefox()
	if err != nil {
		return err
	}
	name, args := firefoxLaunch(runtime.GOOS, firefox, "https://muse.ai/")
	cmd := exec.Command(name, args...)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("cannot open Firefox: %w", err)
	}
	// Reap the launcher: it exits early when it hands off to a running Firefox.
	go func() { _ = cmd.Wait() }()
	return nil
}

// waitForFirefoxSession polls the Firefox cookie store until hatch_sess
// appears, the wait times out, or reading the store fails for good.
func waitForFirefoxSession(ctx context.Context) (map[string]string, error) {
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	timeout := time.NewTimer(loginTimeout)
	defer timeout.Stop()
	var lastErr error
	for {
		cookies, err := firefoxCookies()
		if err == nil && cookies["hatch_sess"] != "" {
			return cookies, nil
		}
		if err != nil {
			if isSQLiteError(err) {
				return nil, err
			}
			lastErr = err
		}
		select {
		case <-ticker.C:
		case <-timeout.C:
			if lastErr != nil {
				return nil, fmt.Errorf("timed out waiting for a Muse login in Firefox: %w", lastErr)
			}
			return nil, errors.New("timed out waiting for a Muse login in Firefox")
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// Detection summarises, without reading any cookie, what browser sign-in can use.
type Detection struct {
	Chromium   string // path of the browser login would launch, "" when none
	Firefox    bool   // a Firefox profile with a cookie database exists
	SQLite     bool   // a sqlite3 new enough for -json is on PATH
	SQLiteNote string // why sqlite3 is unusable, "" when it works
}

// Detect reports the browser sign-in sources available on this machine.
func Detect() Detection {
	chromium, _ := findExecutable()
	probe := probeSQLite()
	detection := Detection{Chromium: chromium, Firefox: firefoxProfileExists(), SQLite: probe.err == nil}
	if probe.err != nil {
		detection.SQLiteNote = probe.err.Error()
	}
	return detection
}
