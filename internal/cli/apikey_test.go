package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Furtsy/musechat/internal/config"
)

func keyFlags(values map[string]string, cfg config.Config) flags {
	return flags{values: values, bools: map[string]bool{}, cfg: cfg}
}

func TestResolveAPIKeyPrecedence(t *testing.T) {
	t.Setenv(APIKeyEnv, "")
	dir := t.TempDir()
	file := filepath.Join(dir, "key")
	if err := os.WriteFile(file, []byte("from-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{ServeAPIKeyFile: file}

	if key, generated, err := resolveAPIKey(keyFlags(map[string]string{"api-key": "from-flag"}, cfg)); err != nil || key != "from-flag" || generated {
		t.Fatalf("flag: %q generated=%v err=%v", key, generated, err)
	}
	t.Setenv(APIKeyEnv, "from-env")
	if key, _, err := resolveAPIKey(keyFlags(nil, cfg)); err != nil || key != "from-env" {
		t.Fatalf("env: %q err=%v", key, err)
	}
	t.Setenv(APIKeyEnv, "")
	if key, _, err := resolveAPIKey(keyFlags(nil, cfg)); err != nil || key != "from-file" {
		t.Fatalf("config file: %q err=%v", key, err)
	}
	other := filepath.Join(dir, "other")
	if err := os.WriteFile(other, []byte("flag-file"), 0o600); err != nil {
		t.Fatal(err)
	}
	if key, _, err := resolveAPIKey(keyFlags(map[string]string{"api-key-file": other}, cfg)); err != nil || key != "flag-file" {
		t.Fatalf("flag file: %q err=%v", key, err)
	}
}

func TestResolveAPIKeyGenerates(t *testing.T) {
	t.Setenv(APIKeyEnv, "")
	key, generated, err := resolveAPIKey(keyFlags(nil, config.Config{}))
	if err != nil || !generated || len(key) != 48 {
		t.Fatalf("key=%q generated=%v err=%v", key, generated, err)
	}
}

func TestReadAPIKeyFileRejectsBadFiles(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	cases := map[string]string{
		"empty":    write("empty", " \n"),
		"two-line": write("two", "a\nb\n"),
		"large":    write("large", strings.Repeat("x", maxAPIKeyFileBytes+1)),
		"dir":      dir,
	}
	for name, path := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := readAPIKeyFile(path); err == nil {
				t.Fatalf("%s should be rejected", path)
			}
		})
	}
	missing := filepath.Join(dir, "absent")
	if _, err := readAPIKeyFile(missing); err == nil {
		t.Fatal("missing file should be rejected")
	}
}
