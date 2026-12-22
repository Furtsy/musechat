package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Furtsy/musechat/internal/agent"
	"github.com/Furtsy/musechat/internal/state"
)

func TestAgentAuditRejectsSymlink(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("MUSE_STATE_DIR", dir)
	target := filepath.Join(t.TempDir(), "target.jsonl")
	if err := os.WriteFile(target, []byte("keep\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "agent-audit.jsonl")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	audit, err := openAgentAudit()
	if err == nil {
		_ = audit.Close()
		t.Fatal("openAgentAudit followed a symlink")
	}
	if data, rerr := os.ReadFile(target); rerr != nil || string(data) != "keep\n" {
		t.Fatalf("audit target changed: %q, %v", data, rerr)
	}
}

func TestAgentAuditWritesCommandsOnly(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	audit, err := openAgentAudit()
	if err != nil {
		t.Fatal(err)
	}
	exit := 3
	audit.write(agent.Event{Type: agent.EvCommand, Command: "go test ./...", Exit: &exit, Millis: 42})
	audit.write(agent.Event{Type: agent.EvMessage, Text: "a secret reply"})
	if err := audit.Close(); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(filepath.Join(state.Dir(), "agent-audit.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 1 {
		t.Fatalf("audit lines = %d: %q", len(lines), data)
	}
	var row struct {
		Time    string `json:"time"`
		Command string `json:"command"`
		Exit    int    `json:"exit"`
		Millis  int64  `json:"ms"`
	}
	if err := json.Unmarshal([]byte(lines[0]), &row); err != nil {
		t.Fatal(err)
	}
	if row.Command != "go test ./..." || row.Exit != 3 || row.Millis != 42 || row.Time == "" {
		t.Fatalf("audit row = %+v", row)
	}
	if strings.Contains(string(data), "secret reply") {
		t.Fatal("audit log must not contain agent text")
	}
}
