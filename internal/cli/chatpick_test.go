package cli

import (
	"strings"
	"testing"

	"github.com/Furtsy/musechat/internal/state"
)

func TestContinueSession(t *testing.T) {
	st := &state.State{CurrentSession: "cur", Sessions: []state.Session{
		{SessionID: "old", UpdatedAt: "2026-01-01T00:00:00Z"},
		{SessionID: "new", UpdatedAt: "2026-02-01T00:00:00Z"},
	}}
	tomb := &state.State{CurrentSession: "gone", DeletedSessions: []string{"new", "gone"}, Sessions: st.Sessions}
	empty := &state.State{}
	onlyCur := &state.State{CurrentSession: "cur"}
	tests := []struct {
		name    string
		st      *state.State
		args    []string
		want    string
		wantErr string
	}{
		{"no flag keeps session", st, []string{"--session", "x"}, "x", ""},
		{"continue", st, []string{"-c"}, "new", ""},
		{"last alias", st, []string{"--last"}, "new", ""},
		{"fallback to current", onlyCur, []string{"--continue"}, "cur", ""},
		{"skips tombstoned", tomb, []string{"-c"}, "old", ""},
		{"nothing to continue", empty, []string{"-c"}, "", "no previous chat"},
		{"conflict new", st, []string{"-c", "--new"}, "", "--new"},
		{"conflict session", st, []string{"--last", "--session", "x"}, "", "--session"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, err := parseArgs(tt.args)
			if err != nil {
				t.Fatal(err)
			}
			got, err := continueSession(tt.st, f)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Fatalf("got %q, %v; want %q", got, err, tt.want)
			}
		})
	}
}

func TestCompletionScriptsOfferChats(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		script, err := completionScript(shell)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(script, "__complete-chats") {
			t.Errorf("%s script lacks chat completion", shell)
		}
		if strings.Contains(script, "@") {
			t.Errorf("%s script has unreplaced placeholder", shell)
		}
	}
	for _, name := range commandNames() {
		if strings.HasPrefix(name, "__") {
			t.Errorf("hidden command %q leaked into completion", name)
		}
	}
}

func TestCompleteChatsOutput(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("MUSE_STATE_DIR", dir)
	st := state.State{Sessions: []state.Session{
		{SessionID: "a\nb", Title: "unsafe id"},
		{SessionID: "dead", Title: "x"},
		{SessionID: "ok", Title: "multi\nline"},
	}, DeletedSessions: []string{"dead"}}
	if err := state.Save(&st); err != nil {
		t.Skipf("cannot save state: %v", err)
	}
	out := captureStdout(t, func() { _ = completeChatsCommand() })
	if out != "ok\tmulti line\n" {
		t.Fatalf("output = %q", out)
	}
}

func TestFishChatCompletionOnlyFirstArgument(t *testing.T) {
	script, err := completionScript("fish")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(script, "test (count (commandline -opc)) -eq 2") {
		t.Fatal("fish chat ids must only complete at the first argument")
	}
}
