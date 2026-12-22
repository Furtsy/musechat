package state

import (
	"os"
	"path/filepath"
	"testing"
)

func lookup(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func TestDefaultDir(t *testing.T) {
	home := t.TempDir()
	xdg := filepath.Join(home, "xdg")
	local := filepath.Join(home, "local")
	roaming := filepath.Join(home, "roaming")

	tests := []struct {
		name string
		goos string
		env  map[string]string
		want string
	}{
		{
			name: "linux",
			goos: "linux",
			want: filepath.Join(home, ".local", "state", appDir),
		},
		{
			name: "linux xdg",
			goos: "linux",
			env:  map[string]string{"XDG_STATE_HOME": xdg},
			want: filepath.Join(xdg, appDir),
		},
		{
			name: "linux relative xdg is ignored",
			goos: "linux",
			env:  map[string]string{"XDG_STATE_HOME": "relative-state"},
			want: filepath.Join(home, ".local", "state", appDir),
		},
		{
			name: "macOS",
			goos: "darwin",
			want: filepath.Join(home, "Library", "Application Support", appDir),
		},
		{
			name: "macOS xdg",
			goos: "darwin",
			env:  map[string]string{"XDG_STATE_HOME": xdg},
			want: filepath.Join(xdg, appDir),
		},
		{
			name: "windows local app data",
			goos: "windows",
			env:  map[string]string{"LOCALAPPDATA": local},
			want: filepath.Join(local, appDir),
		},
		{
			name: "windows never uses roaming app data",
			goos: "windows",
			env: map[string]string{
				"APPDATA":        roaming,
				"XDG_STATE_HOME": xdg,
			},
			want: filepath.Join(home, "AppData", "Local", appDir),
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := defaultDir(test.goos, lookup(test.env), home); got != test.want {
				t.Fatalf("defaultDir() = %q, want %q", got, test.want)
			}
		})
	}
}

func TestDefaultDirWithoutHome(t *testing.T) {
	xdg := filepath.Join(t.TempDir(), "state")
	if got := defaultDir("linux", lookup(map[string]string{"XDG_STATE_HOME": xdg}), ""); got != filepath.Join(xdg, appDir) {
		t.Fatalf("linux xdg without home = %q", got)
	}
	if got := defaultDir("linux", lookup(nil), ""); got != "" {
		t.Fatalf("linux without home = %q, want empty", got)
	}
	local := filepath.Join(t.TempDir(), "local")
	if got := defaultDir("windows", lookup(map[string]string{"LOCALAPPDATA": local}), ""); got != filepath.Join(local, appDir) {
		t.Fatalf("windows local without home = %q", got)
	}
	if got := defaultDir("windows", lookup(nil), ""); got != "" {
		t.Fatalf("windows without home = %q, want empty", got)
	}
}

func TestEmptyNewDirectoryBeatsLegacy(t *testing.T) {
	home := t.TempDir()
	legacy := filepath.Join(home, legacyName)
	if err := os.MkdirAll(legacy, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacy, "session.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	xdg := filepath.Join(t.TempDir(), "state")
	current := filepath.Join(xdg, appDir)
	if err := os.MkdirAll(current, 0o700); err != nil {
		t.Fatal(err)
	}
	if got := pickDir("linux", lookup(map[string]string{"XDG_STATE_HOME": xdg}), home); got != current {
		t.Fatalf("empty new directory = %q, want %q", got, current)
	}
}

func TestPickDirWithoutHome(t *testing.T) {
	if got := pickDir("linux", lookup(nil), ""); got != "" {
		t.Fatalf("pickDir without home = %q, want empty", got)
	}
}

func TestPickDirPrecedence(t *testing.T) {
	home := t.TempDir()
	legacy := filepath.Join(home, legacyName)
	if err := os.MkdirAll(legacy, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacy, "session.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}

	override := filepath.Join(t.TempDir(), "override")
	if got := pickDir("linux", lookup(map[string]string{"MUSE_STATE_DIR": override}), home); got != override {
		t.Fatalf("override = %q, want %q", got, override)
	}

	xdg := filepath.Join(t.TempDir(), "state")
	current := filepath.Join(xdg, appDir)
	if got := pickDir("linux", lookup(map[string]string{"XDG_STATE_HOME": xdg}), home); got != legacy {
		t.Fatalf("legacy fallback = %q, want %q", got, legacy)
	}

	if err := os.MkdirAll(current, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(current, "session.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := pickDir("linux", lookup(map[string]string{"XDG_STATE_HOME": xdg}), home); got != current {
		t.Fatalf("new location = %q, want %q", got, current)
	}
}
