package state

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestExpandHome(t *testing.T) {
	home := t.TempDir()
	if got := ExpandHome("~", home); got != home {
		t.Fatalf("~ = %q", got)
	}
	if got, want := ExpandHome("~/muse/state", home), filepath.Join(home, "muse", "state"); got != want {
		t.Fatalf("~/muse/state = %q, want %q", got, want)
	}
	if got := ExpandHome("~", ""); got != "" {
		t.Fatalf("~ without home = %q, want empty", got)
	}
	if got := ExpandHome("~/x", ""); got != "" {
		t.Fatalf("~/x without home = %q, want empty", got)
	}
	// A name that merely starts with a tilde is an ordinary relative path.
	if got := ExpandHome("~other", home); !filepath.IsAbs(got) || strings.HasPrefix(got, home) {
		t.Fatalf("~other = %q", got)
	}
}

func TestPickDirExpandsTildeInEnv(t *testing.T) {
	home := t.TempDir()
	got := pickDir("linux", lookup(map[string]string{"MUSE_STATE_DIR": "~/custom"}), home)
	if want := filepath.Join(home, "custom"); got != want {
		t.Fatalf("pickDir = %q, want %q", got, want)
	}
	if got := pickDir("linux", lookup(map[string]string{"MUSE_STATE_DIR": "~/custom"}), ""); got != "" {
		t.Fatalf("pickDir with unknown home = %q, want empty", got)
	}
}

func TestCheckSudo(t *testing.T) {
	env := func(uid string) func(string) string {
		return lookup(map[string]string{"SUDO_UID": uid})
	}
	userDir := "/home/ann/.local/state/muse-cli"
	cases := []struct {
		name    string
		euid    int
		uid     string
		goos    string
		home    string
		dir     string
		wantErr bool
	}{
		{"plain user", 1000, "", "linux", "/home/ann", userDir, false},
		{"sudo keeps user HOME", 0, "1000", "linux", "/home/ann", userDir, true},
		{"sudo with root HOME", 0, "1000", "linux", "/root", "/root/.local/state/muse-cli", false},
		{"sudo on macOS keeps user HOME", 0, "501", "darwin", "/Users/ann", "/Users/ann/Library/Application Support/muse-cli", true},
		{"sudo with explicit dir elsewhere", 0, "1000", "linux", "/home/ann", "/srv/muse", false},
		{"real root login", 0, "", "linux", "/home/ann", userDir, false},
		{"SUDO_UID zero", 0, "0", "linux", "/home/ann", userDir, false},
		{"windows", 0, "1000", "windows", `C:\Users\ann`, `C:\Users\ann\x`, false},
	}
	for _, tc := range cases {
		err := checkSudo(tc.euid, env(tc.uid), tc.goos, tc.home, tc.dir)
		if (err != nil) != tc.wantErr {
			t.Errorf("%s: err = %v, wantErr %v", tc.name, err, tc.wantErr)
		}
	}
}

func TestEnsureDirRefusesForeignOwner(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	foreign := func(os.FileInfo) (int, bool) { return 0, true }
	err := ensureDir(dir, "linux", 1000, foreign)
	if err == nil || !strings.Contains(err.Error(), "owned by uid 0") || !strings.Contains(err.Error(), "sudo chown -R $USER "+dir) {
		t.Fatalf("err = %v", err)
	}
	mine := func(os.FileInfo) (int, bool) { return 1000, true }
	if err := ensureDir(dir, "linux", 1000, mine); err != nil {
		t.Fatalf("own directory: %v", err)
	}
	unknown := func(os.FileInfo) (int, bool) { return 0, false }
	if err := ensureDir(dir, "linux", 1000, unknown); err != nil {
		t.Fatalf("unknown owner: %v", err)
	}
	if err := ensureDir(dir, "linux", 0, foreign); err != nil {
		t.Fatalf("root may use any directory: %v", err)
	}
	if err := ensureDir(dir, "windows", 1000, foreign); err != nil {
		t.Fatalf("windows skips ownership: %v", err)
	}
}

func TestWriteFileAtomicSyncsFileAndDirectory(t *testing.T) {
	var synced []string
	old := fsync
	fsync = func(f *os.File) error {
		synced = append(synced, f.Name())
		return nil
	}
	defer func() { fsync = old }()

	dir := t.TempDir()
	target := filepath.Join(dir, "session.json")
	if err := WriteFileAtomic(target, []byte("{}")); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != "{}" {
		t.Fatalf("content = %q, err = %v", data, err)
	}
	if len(synced) == 0 || !strings.HasSuffix(synced[0], ".tmp") {
		t.Fatalf("temp file was not synced before rename: %v", synced)
	}
	if runtime.GOOS != "windows" && (len(synced) != 2 || filepath.Clean(synced[1]) != filepath.Clean(dir)) {
		t.Fatalf("directory was not synced: %v", synced)
	}
}
