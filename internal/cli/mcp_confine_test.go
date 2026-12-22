package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestConfineTo(t *testing.T) {
	root := t.TempDir()
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	inside := filepath.Join(root, "out")
	if err := os.Mkdir(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()

	cases := []struct {
		name string
		dir  string
		want string
		bad  bool
	}{
		{name: "default", dir: "", want: filepath.Join(root, defaultExportDir)},
		{name: "relative", dir: "out", want: inside},
		{name: "new relative", dir: "new/nested", want: filepath.Join(root, "new", "nested")},
		{name: "absolute inside", dir: inside, want: inside},
		{name: "dot", dir: ".", want: root},
		{name: "parent", dir: "..", bad: true},
		{name: "parent nested", dir: "out/../../x", bad: true},
		{name: "absolute outside", dir: outside, bad: true},
		{name: "nul", dir: "out\x00x", bad: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := confineTo(root, tc.dir)
			if tc.bad {
				if err == nil {
					t.Fatalf("confineTo(%q) = %q, want error", tc.dir, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("confineTo(%q): %v", tc.dir, err)
			}
			if got != tc.want {
				t.Fatalf("confineTo(%q) = %q, want %q", tc.dir, got, tc.want)
			}
		})
	}
}

func TestConfineToRejectsSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	link := filepath.Join(root, "link")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if got, err := confineTo(root, "link"); err == nil {
		t.Fatalf("confineTo(link) = %q, want error", got)
	}
	if got, err := confineTo(root, filepath.Join("link", "sub")); err == nil {
		t.Fatalf("confineTo(link/sub) = %q, want error", got)
	}
}

func TestConfineToRejectsUNCAndDevicePaths(t *testing.T) {
	root := t.TempDir()
	bad := []string{
		`\\attacker\share\x`,
		`\\localhost\C$\Windows\win.ini`,
		`\\?\GLOBALROOT\Device\HarddiskVolumeShadowCopy1`,
		`\\.\pipe\musechat-test`,
		`//attacker/share/x`,
		`//?/C:/Windows/win.ini`,
		`/\attacker/share/x`,
	}
	for _, dir := range bad {
		done := make(chan error, 1)
		go func(dir string) {
			_, err := confineTo(root, dir)
			done <- err
		}(dir)
		select {
		case err := <-done:
			if err == nil {
				t.Errorf("confineTo(%q) succeeded, want rejection", dir)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("confineTo(%q) blocked; it must not touch the network or a device", dir)
		}
	}
}

func TestConfineDirUsesWorkingDirectory(t *testing.T) {
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		t.Fatal(err)
	}
	got, err := confineDir(defaultExportDir)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(got, resolved) {
		t.Fatalf("confineDir(%q) = %q, outside %q", defaultExportDir, got, resolved)
	}
}

func TestConfineRejectsBroadRoots(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		t.Skip("home directory unavailable")
	}
	if resolved, err := filepath.EvalSymlinks(home); err == nil {
		home = resolved
	}
	fsRoot := filepath.VolumeName(home) + string(filepath.Separator)
	if err := checkBroadRoot(fsRoot); err == nil {
		t.Fatal("filesystem root must be rejected")
	}
	if err := checkBroadRoot(home); err == nil {
		t.Fatal("home directory must be rejected")
	}
	if parent := filepath.Dir(home); parent != home {
		if err := checkBroadRoot(parent); err == nil {
			t.Fatalf("ancestor of home %q must be rejected", parent)
		}
	}
	if _, err := confineTo(home, defaultExportDir); err == nil {
		t.Fatal("confining to the home directory must fail")
	}
	project := filepath.Join(home, "project")
	if err := checkBroadRoot(project); err != nil {
		t.Fatalf("a project below home must be allowed: %v", err)
	}
}
