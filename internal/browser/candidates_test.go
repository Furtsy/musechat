package browser

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fakeEnv(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func fakeLookup(existing ...string) (lookupFunc, *[]string) {
	set := map[string]bool{}
	for _, item := range existing {
		set[item] = true
	}
	var tried []string
	return func(candidate string) (string, bool) {
		tried = append(tried, candidate)
		return candidate, set[candidate]
	}, &tried
}

func TestPickExecutableOverrideFirst(t *testing.T) {
	lookup, _ := fakeLookup("/opt/custom", "google-chrome")
	got, err := pickExecutable("linux", fakeEnv(map[string]string{"MUSE_BROWSER": "/opt/custom"}), "", lookup)
	if err != nil || got != "/opt/custom" {
		t.Fatalf("got %q err %v", got, err)
	}
	// A missing override falls back to the list.
	got, err = pickExecutable("linux", fakeEnv(map[string]string{"MUSE_BROWSER": "/nope"}), "", lookup)
	if err != nil || got != "google-chrome" {
		t.Fatalf("fallback got %q err %v", got, err)
	}
}

func TestPickExecutablePrefersDefaultFamily(t *testing.T) {
	lookup, _ := fakeLookup("google-chrome", "brave-browser")
	got, _ := pickExecutable("linux", fakeEnv(nil), "brave", lookup)
	if got != "brave-browser" {
		t.Fatalf("default brave: got %q", got)
	}
	got, _ = pickExecutable("linux", fakeEnv(nil), "", lookup)
	if got != "google-chrome" {
		t.Fatalf("no default: got %q", got)
	}
	// Default browser not installed: ordered list still works.
	got, _ = pickExecutable("linux", fakeEnv(nil), "vivaldi", lookup)
	if got != "google-chrome" {
		t.Fatalf("missing default: got %q", got)
	}
}

func TestPickExecutableNotFound(t *testing.T) {
	lookup, _ := fakeLookup()
	_, err := pickExecutable("linux", fakeEnv(nil), "", lookup)
	if err == nil || !strings.Contains(err.Error(), "Brave") || !strings.Contains(err.Error(), "Chromium-based") {
		t.Fatalf("err = %v", err)
	}
}

func targets(goos string, env map[string]string) []string {
	var out []string
	for _, candidate := range chromiumCandidates(goos, fakeEnv(env)) {
		out = append(out, candidate.target)
	}
	return out
}

func indexOf(list []string, want string) int {
	for i, item := range list {
		if item == want {
			return i
		}
	}
	return -1
}

func TestWindowsCandidates(t *testing.T) {
	list := targets("windows", map[string]string{
		"ProgramFiles":      `C:\PF`,
		"ProgramFiles(x86)": `C:\PF86`,
		"LOCALAPPDATA":      `C:\Users\u\AppData\Local`,
	})
	for _, want := range []string{
		`C:\PF\Google\Chrome\Application\chrome.exe`,
		`C:\PF86\Google\Chrome\Application\chrome.exe`,
		`C:\Users\u\AppData\Local\Google\Chrome\Application\chrome.exe`,
		`C:\PF\Microsoft\Edge\Application\msedge.exe`,
		`C:\Users\u\AppData\Local\BraveSoftware\Brave-Browser\Application\brave.exe`,
		`C:\Users\u\AppData\Local\Vivaldi\Application\vivaldi.exe`,
		`C:\Users\u\AppData\Local\Programs\Opera\opera.exe`,
	} {
		if indexOf(list, want) < 0 {
			t.Errorf("missing %q in %v", want, list)
		}
	}
	if indexOf(list, `C:\PF\Google\Chrome\Application\chrome.exe`) > indexOf(list, `C:\PF\Microsoft\Edge\Application\msedge.exe`) {
		t.Error("Chrome must come before Edge")
	}
	// Without env vars the Program Files defaults apply and no empty root leaks in.
	for _, target := range targets("windows", nil) {
		if strings.HasPrefix(target, `\`) {
			t.Errorf("empty root produced %q", target)
		}
	}
	if indexOf(targets("windows", nil), `C:\Program Files\Google\Chrome\Application\chrome.exe`) < 0 {
		t.Error("default Program Files path missing")
	}
}

func TestDarwinAndLinuxCandidates(t *testing.T) {
	mac := targets("darwin", nil)
	for _, want := range []string{
		"/Applications/Brave Browser.app/Contents/MacOS/Brave Browser",
		"/Applications/Vivaldi.app/Contents/MacOS/Vivaldi",
		"/Applications/Opera.app/Contents/MacOS/Opera",
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
	} {
		if indexOf(mac, want) < 0 {
			t.Errorf("mac missing %q", want)
		}
	}
	linux := targets("linux", nil)
	for _, want := range []string{"brave-browser", "brave", "vivaldi", "opera", "google-chrome", "chromium", "microsoft-edge"} {
		if indexOf(linux, want) < 0 {
			t.Errorf("linux missing %q", want)
		}
	}
}

func TestOrderCandidatesKeepsRelativeOrder(t *testing.T) {
	ordered := orderCandidates(chromiumCandidates("linux", nil), "edge")
	if ordered[0].family != "edge" || ordered[1].family != "edge" {
		t.Fatalf("edge not first: %v", ordered[:3])
	}
	if ordered[2].family != "chrome" {
		t.Fatalf("rest out of order: %v", ordered[:4])
	}
}

func TestChromiumFamily(t *testing.T) {
	cases := map[string]string{
		"ChromeHTML": "chrome", "MSEdgeHTM": "edge", "BraveHTML": "brave", "VivaldiHTM.ABC": "vivaldi",
		"OperaStable": "opera", "chromium-browser.desktop": "chromium", "brave-browser.desktop": "brave",
		"google-chrome.desktop": "chrome", "FirefoxURL": "", "": "",
	}
	for text, want := range cases {
		if got := chromiumFamily(text); got != want {
			t.Errorf("chromiumFamily(%q) = %q, want %q", text, got, want)
		}
	}
	if classifyBrowser("VivaldiHTM") != "chromium" || classifyBrowser("OperaStable") != "chromium" {
		t.Error("vivaldi/opera must classify as chromium")
	}
}

func TestDetectReportsSQLiteProblem(t *testing.T) {
	reason := sqliteError("sqlite3 is missing")
	stubSQLite(t, func() sqliteProbeResult { return sqliteProbeResult{err: reason} })

	detection := Detect()

	if detection.SQLite || !strings.Contains(detection.SQLiteNote, "missing") {
		t.Fatalf("detection = %+v", detection)
	}
}

func TestLookupOneResolvesPathsAndCommands(t *testing.T) {
	file := filepath.Join(t.TempDir(), "browser.exe")
	if err := os.WriteFile(file, []byte("x"), 0o700); err != nil {
		t.Fatal(err)
	}

	if got, ok := lookupOne(file); !ok || got != file {
		t.Fatalf("lookupOne(%q) = %q, %v", file, got, ok)
	}
	if _, ok := lookupOne(filepath.Join(t.TempDir(), "absent-browser")); ok {
		t.Fatal("lookupOne accepted a missing path")
	}
	if _, ok := lookupOne("definitely-not-a-real-browser-command-xyz"); ok {
		t.Fatal("lookupOne accepted a missing command")
	}
	if path, ok := lookupOne("go"); !ok || path == "" {
		t.Fatalf("lookupOne(\"go\") = %q, %v", path, ok)
	}
}

func TestFindCandidateReturnsFirstExisting(t *testing.T) {
	file := filepath.Join(t.TempDir(), "browser.exe")
	if err := os.WriteFile(file, []byte("x"), 0o700); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(t.TempDir(), "missing")

	got, ok := findCandidate([]string{missing, file, "also-missing"})

	if !ok || got != file {
		t.Fatalf("findCandidate = %q, %v", got, ok)
	}
	if _, ok := findCandidate([]string{"missing-one", "missing-two"}); ok {
		t.Fatal("findCandidate found a nonexistent candidate")
	}
}
