package tui

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestOSC52(t *testing.T) {
	seq := osc52("hi")
	if !strings.HasPrefix(seq, "\x1b]52;c;") || !strings.HasSuffix(seq, "\x07") {
		t.Fatalf("sequence = %q", seq)
	}
	encoded := strings.TrimSuffix(strings.TrimPrefix(seq, "\x1b]52;c;"), "\x07")
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || string(decoded) != "hi" {
		t.Fatalf("payload = %q err=%v", decoded, err)
	}
}

func TestFindListsMatches(t *testing.T) {
	m := newTestModel(t, 100, 30, false)
	m.addMessage(RoleUser, "where is the needle")
	m.addMessage(RoleMuse, "the NEEDLE is here")
	m.addMessage(RoleInfo, "needle in info is ignored")
	m.find("needle")
	last := m.msgs[len(m.msgs)-1]
	if last.Role != RoleInfo || !strings.Contains(last.Text, "You:") || !strings.Contains(last.Text, "Muse:") {
		t.Fatalf("find output = %+v", last)
	}
	if strings.Contains(last.Text, "info is ignored") {
		t.Fatal("info messages must not be searched")
	}
}

func TestCopyLastCodeBlock(t *testing.T) {
	m := newTestModel(t, 100, 30, false)
	m.addMessage(RoleMuse, "```go\nfmt.Println(1)\n```")
	before := len(m.msgs)
	if cmd := m.copyLastCode(nil); cmd == nil {
		t.Fatal("copy returned no command")
	}
	if len(m.msgs) != before {
		t.Fatal("note must wait for the copy result")
	}
}

func TestExportChatDemo(t *testing.T) {
	m := newTestModel(t, 100, 30, false)
	run(t, m, m.exportChat())
	last := m.msgs[len(m.msgs)-1]
	if !strings.Contains(last.Text, "muse-export/demo-main.md") {
		t.Fatalf("export note = %q", last.Text)
	}
}

func TestOSCCommandWritesToStdout(t *testing.T) {
	var out strings.Builder
	cmd := &oscCommand{seq: osc52("hi")}
	cmd.SetStdout(&out)
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out.String(), "\x1b]52;c;") {
		t.Fatalf("output = %q", out.String())
	}
}
