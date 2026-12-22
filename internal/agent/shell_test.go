package agent

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fakeInfo struct {
	name string
	mode fs.FileMode
}

func (f fakeInfo) Name() string       { return f.name }
func (f fakeInfo) Size() int64        { return 1 }
func (f fakeInfo) Mode() fs.FileMode  { return f.mode }
func (f fakeInfo) ModTime() time.Time { return time.Time{} }
func (f fakeInfo) IsDir() bool        { return f.mode.IsDir() }
func (f fakeInfo) Sys() any           { return nil }

func fakeStat(files map[string]fs.FileMode) statFunc {
	return func(p string) (fs.FileInfo, error) {
		if m, ok := files[p]; ok {
			return fakeInfo{filepath.Base(p), m}, nil
		}
		return nil, fs.ErrNotExist
	}
}

func TestUnixShellUsesAbsolutePath(t *testing.T) {
	got, err := unixShell(fakeStat(map[string]fs.FileMode{"/bin/sh": 0o755, "/usr/bin/sh": 0o755}))
	if err != nil || got != "/bin/sh" {
		t.Fatalf("got %q, %v", got, err)
	}
	got, err = unixShell(fakeStat(map[string]fs.FileMode{"/usr/bin/sh": 0o755}))
	if err != nil || got != "/usr/bin/sh" {
		t.Fatalf("fallback: got %q, %v", got, err)
	}
}

func TestUnixShellRefusesMissingOrUnusable(t *testing.T) {
	for name, files := range map[string]map[string]fs.FileMode{
		"none":           {},
		"directory":      {"/bin/sh": fs.ModeDir | 0o755},
		"not executable": {"/bin/sh": 0o644, "/usr/bin/sh": 0o600},
		"device":         {"/bin/sh": fs.ModeDevice | 0o755},
	} {
		if got, err := unixShell(fakeStat(files)); err == nil {
			t.Errorf("%s: want refusal, got %q", name, got)
		}
	}
}

func envOf(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestWindowsShellUsesSystemRoot(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Windows")
	want := filepath.Join(root, "System32", "cmd.exe")
	got, err := windowsShell(envOf(map[string]string{"SystemRoot": root, "ComSpec": `C:\evil\cmd.exe`}), fakeStat(map[string]fs.FileMode{want: 0o644}))
	if err != nil || got != want {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestWindowsShellComSpecOnlyUnderSystemRoot(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Windows")
	inside := filepath.Join(root, "SysWOW64", "cmd.exe")
	outside := filepath.Join(filepath.Dir(root), "Windows-evil", "cmd.exe")
	got, err := windowsShell(envOf(map[string]string{"SystemRoot": root, "ComSpec": inside}), fakeStat(map[string]fs.FileMode{inside: 0o644}))
	if err != nil || got != inside {
		t.Fatalf("inside: got %q, %v", got, err)
	}
	if got, err := windowsShell(envOf(map[string]string{"SystemRoot": root, "ComSpec": outside}), fakeStat(map[string]fs.FileMode{outside: 0o644})); err == nil {
		t.Fatalf("ComSpec outside SystemRoot accepted: %q", got)
	}
}

func TestWindowsShellRefuses(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Windows")
	if _, err := windowsShell(envOf(nil), fakeStat(nil)); err == nil {
		t.Error("empty SystemRoot must be refused")
	}
	if _, err := windowsShell(envOf(map[string]string{"SystemRoot": "relative"}), fakeStat(nil)); err == nil {
		t.Error("relative SystemRoot must be refused")
	}
	if _, err := windowsShell(envOf(map[string]string{"SystemRoot": root}), fakeStat(nil)); err == nil {
		t.Error("missing cmd.exe must be refused")
	}
	dir := filepath.Join(root, "System32", "cmd.exe")
	if _, err := windowsShell(envOf(map[string]string{"SystemRoot": root}), fakeStat(map[string]fs.FileMode{dir: fs.ModeDir | 0o755})); err == nil {
		t.Error("directory named cmd.exe must be refused")
	}
}

func TestShellCommandIgnoresPlantedShellInCwd(t *testing.T) {
	cmd, err := shellCommand(t.Context(), "echo hi")
	if err != nil {
		t.Skip("no system shell:", err)
	}
	if !filepath.IsAbs(cmd.Path) {
		t.Fatalf("shell path %q is not absolute", cmd.Path)
	}
}

func TestCommandPromptStatesFullPermissions(t *testing.T) {
	var out bytes.Buffer
	a := &Approver{In: approverReader("n\n"), Out: &out, Interactive: true}
	a.Command("make deploy")
	for _, want := range []string{"YOUR full user permissions", "OUTSIDE this folder"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("command prompt lacks %q: %q", want, out.String())
		}
	}
}

func TestConsentNoticeStatesCommandsAreNotConfined(t *testing.T) {
	if !strings.Contains(ConsentNotice, "full user permissions") || !strings.Contains(ConsentNotice, "outside this folder") {
		t.Error("consent notice must say commands run with full user permissions outside the folder")
	}
}

func TestConsentRejectsBadMarkers(t *testing.T) {
	cases := map[string]func(t *testing.T, path string){
		"empty file": func(t *testing.T, p string) {
			if err := os.WriteFile(p, nil, 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"wrong content": func(t *testing.T, p string) {
			if err := os.WriteFile(p, []byte("2026-01-01T00:00:00Z\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"old version": func(t *testing.T, p string) {
			if err := os.WriteFile(p, []byte("muse-agent-consent v1\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"directory": func(t *testing.T, p string) {
			if err := os.Mkdir(p, 0o700); err != nil {
				t.Fatal(err)
			}
		},
		"symlink": func(t *testing.T, p string) {
			target := filepath.Join(filepath.Dir(p), "real")
			if err := os.WriteFile(target, []byte(consentLine()+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, p); err != nil {
				t.Skip("symlinks unavailable:", err)
			}
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			setup(t, filepath.Join(dir, consentFile))
			if HasConsent(dir) {
				t.Fatal("must not count as consent")
			}
		})
	}
}

func TestRecordConsentReplacesPlantedObjects(t *testing.T) {
	for _, plant := range []string{"symlink", "directory", "garbage"} {
		t.Run(plant, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "state")
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, consentFile)
			victim := filepath.Join(t.TempDir(), "victim")
			switch plant {
			case "symlink":
				if err := os.WriteFile(victim, []byte("keep"), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(victim, path); err != nil {
					t.Skip("symlinks unavailable:", err)
				}
			case "directory":
				if err := os.Mkdir(path, 0o700); err != nil {
					t.Fatal(err)
				}
			default:
				if err := os.WriteFile(path, []byte("junk"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if err := RecordConsent(dir); err != nil {
				t.Fatal(err)
			}
			if !HasConsent(dir) {
				t.Fatal("consent should be stored")
			}
			if plant == "symlink" {
				if b, _ := os.ReadFile(victim); string(b) != "keep" {
					t.Fatalf("write followed the symlink: %q", b)
				}
			}
		})
	}
}

func TestRecordConsentFailsClosedOnNonEmptyDirectory(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, consentFile)
	if err := os.MkdirAll(filepath.Join(path, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := RecordConsent(dir); err == nil {
		t.Fatal("must fail when the marker cannot be replaced")
	}
	if HasConsent(dir) {
		t.Fatal("no consent may be recorded")
	}
}
