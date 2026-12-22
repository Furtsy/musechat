package config

import (
	"os"
	"path/filepath"
	"testing"
)

func FuzzLoadFrom(f *testing.F) {
	for _, seed := range []string{
		"format = \"json\"\n",
		"[agent]\nallow_commands = [\"go test*\"]\n",
		"request_timeout = \"90s\"\nproxy = \"http://127.0.0.1:8080\"\n",
		"unknown = 1\n",
		"[agent\n",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, body string) {
		if len(body) > 64<<10 {
			t.Skip()
		}
		path := filepath.Join(t.TempDir(), "config.toml")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Skip()
		}
		_, _ = LoadFrom(path)
	})
}
