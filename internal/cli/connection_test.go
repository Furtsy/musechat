package cli

import (
	"errors"
	"os"
	"testing"

	"github.com/Furtsy/musechat/internal/state"
)

// Commands such as `open` and a one-shot `chat` rely on withConnection to
// persist refreshed tokens, VM identity and sessions even when the command
// itself failed, while sentinel errors suppress saving.
func TestSaveAfterPersistsOnErrorAndSkipsSentinels(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	st := state.Empty()
	st.CurrentSession = "chat-1"

	boom := errors.New("boom")
	if err := saveAfter(&st, boom); !errors.Is(err, boom) {
		t.Fatalf("err=%v", err)
	}
	if loaded, err := state.Load(); err != nil || loaded.CurrentSession != "chat-1" {
		t.Fatalf("failed command did not persist state: %q %v", loaded.CurrentSession, err)
	}
	if err := os.Remove(state.Path()); err != nil {
		t.Fatal(err)
	}
	st.CurrentSession = "skip"
	for _, skip := range []error{errStateChanged, errSkipSave} {
		if err := saveAfter(&st, skip); err != nil {
			t.Fatalf("%v: %v", skip, err)
		}
		if _, err := os.Stat(state.Path()); !os.IsNotExist(err) {
			t.Fatalf("%v still saved state (stat err=%v)", skip, err)
		}
	}
	if err := saveAfter(&st, nil); err != nil {
		t.Fatal(err)
	}
	if loaded, err := state.Load(); err != nil || loaded.CurrentSession != "skip" {
		t.Fatalf("state not persisted: %q %v", loaded.CurrentSession, err)
	}
}

func TestWithSideSessionRestoresChatAndList(t *testing.T) {
	st := &state.State{CurrentSession: "mine", Sessions: []state.Session{{SessionID: "mine"}}}
	withSideSession(st, func() {
		st.CurrentSession = "side"
		st.Sessions[0].UpdatedAt = "changed"
		st.Sessions = append(st.Sessions, state.Session{SessionID: "side"})
	})
	if st.CurrentSession != "mine" || len(st.Sessions) != 1 || st.Sessions[0].UpdatedAt != "" {
		t.Fatalf("side chat leaked: current=%q sessions=%+v", st.CurrentSession, st.Sessions)
	}
}
