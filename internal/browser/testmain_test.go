package browser

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

const fakeSQLiteEnv = "MUSE_TEST_FAKE_SQLITE"

// TestMain lets the test binary impersonate sqlite3. readFirefoxCookies runs
// the path from probeSQLite with sqlite3 arguments; starting the test binary
// itself with fakeSQLiteEnv set prints canned output and exits before the
// testing package ever parses those arguments.
func TestMain(m *testing.M) {
	if mode := os.Getenv(fakeSQLiteEnv); mode != "" {
		switch mode {
		case "rows":
			fmt.Print(`[{"name":"hatch_sess","value":"v","domain":".muse.ai"},{"name":"noise","value":"n","domain":"evil.test"}]`)
		case "garbage":
			fmt.Print("not json")
		case "fail":
			fmt.Fprintln(os.Stderr, "fake sqlite3: unable to open database")
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// stubSQLite replaces the once-per-process sqlite3 probe for one test.
func stubSQLite(t *testing.T, probe func() sqliteProbeResult) {
	t.Helper()
	original := probeSQLite
	probeSQLite = probe
	t.Cleanup(func() { probeSQLite = original })
}

// fakeSQLiteProbe points the probe at the test binary, which TestMain turns
// into a sqlite3 stand-in that returns the requested canned output.
func fakeSQLiteProbe(t *testing.T, mode string) {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(fakeSQLiteEnv, mode)
	stubSQLite(t, func() sqliteProbeResult {
		return sqliteProbeResult{path: executable}
	})
}

// sandboxEmptyHome points every Firefox location at a fresh temporary home.
func sandboxEmptyHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	for _, key := range []string{"APPDATA", "HOME", "USERPROFILE", "XDG_CONFIG_HOME"} {
		t.Setenv(key, home)
	}
	return home
}

// sandboxFirefoxProfile isolates the Firefox locations and plants a profile
// whose cookies.sqlite exists, returning the profile directory.
func sandboxFirefoxProfile(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	for _, key := range []string{"APPDATA", "HOME", "USERPROFILE", "XDG_CONFIG_HOME"} {
		t.Setenv(key, home)
	}
	roots := firefoxRoots(runtime.GOOS, home, os.Getenv)
	if len(roots) == 0 {
		t.Fatal("no Firefox roots for the sandbox home")
	}
	profile := filepath.Join(roots[0], "Profiles", "test.default")
	if err := os.MkdirAll(profile, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(profile, "cookies.sqlite"), []byte("db"), 0o600); err != nil {
		t.Fatal(err)
	}
	return profile
}
