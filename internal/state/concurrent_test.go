package state

import (
	"fmt"
	"os"
	"sync"
	"testing"
)

func signedIn(t *testing.T, cookie, viewer string) State {
	t.Helper()
	st := Empty()
	st.Cookies["hatch_sess"] = cookie
	st.ViewerID = viewer
	return st
}

func mustSave(t *testing.T, st *State) {
	t.Helper()
	if err := Save(st); err != nil {
		t.Fatal(err)
	}
}

func mustLoad(t *testing.T) State {
	t.Helper()
	st, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func TestStaleProcessDoesNotUndoLogout(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	first := signedIn(t, "sess-a", "v1")
	mustSave(t, &first)

	server := mustLoad(t)                     // a long-running `musechat serve`
	if err := os.Remove(Path()); err != nil { // `musechat logout`
		t.Fatal(err)
	}
	server.Cookies["hatch_sess"] = "rotated-by-server"
	server.CurrentSession = "chat-1"
	mustSave(t, &server)

	if got := mustLoad(t); got.LoggedIn() {
		t.Fatalf("a stale process signed the user back in: %+v", got)
	}
}

func TestStaleProcessKeepsNewerLogin(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	old := signedIn(t, "expired", "v1")
	mustSave(t, &old)

	mcp := mustLoad(t)

	login := mustLoad(t) // `musechat login` in another terminal
	fresh := Clear(login)
	fresh.Cookies["hatch_sess"] = "fresh"
	fresh.ViewerID = "v1"
	mustSave(t, &fresh)

	mcp.Sessions = []Session{{SessionID: "from-mcp", Title: "kept", UpdatedAt: "2026-12-15T10:00:00Z"}}
	mustSave(t, &mcp)

	got := mustLoad(t)
	if got.Cookies["hatch_sess"] != "fresh" {
		t.Fatalf("the newer login was overwritten: %q", got.Cookies["hatch_sess"])
	}
	if len(got.Sessions) != 1 || got.Sessions[0].SessionID != "from-mcp" {
		t.Fatalf("chat list of the same account was not merged: %+v", got.Sessions)
	}
}

func TestOtherAccountChatsAreNotMerged(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	a := signedIn(t, "sess-a", "alice")
	mustSave(t, &a)
	stale := mustLoad(t)

	b := Clear(mustLoad(t))
	b.Cookies["hatch_sess"] = "sess-b"
	b.ViewerID = "bob"
	mustSave(t, &b)

	stale.Sessions = []Session{{SessionID: "alice-chat", UpdatedAt: "2026-12-15T10:00:00Z"}}
	mustSave(t, &stale)

	got := mustLoad(t)
	if got.ViewerID != "bob" || len(got.Sessions) != 0 {
		t.Fatalf("alice's chat leaked into bob's state: %+v", got)
	}
}

func TestExplicitLoginWinsOverOtherChange(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	a := signedIn(t, "sess-a", "v1")
	mustSave(t, &a)
	loginProcess := mustLoad(t)

	other := mustLoad(t)
	other.Cookies["hatch_sess"] = "rotated"
	mustSave(t, &other)

	fresh := Clear(loginProcess)
	fresh.Cookies["hatch_sess"] = "chosen"
	mustSave(t, &fresh)
	if got := mustLoad(t); got.Cookies["hatch_sess"] != "chosen" {
		t.Fatalf("explicit login lost: %q", got.Cookies["hatch_sess"])
	}
}

func TestConcurrentSavesKeepEveryChat(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	base := signedIn(t, "sess", "v1")
	mustSave(t, &base)
	const writers = 8
	var wg sync.WaitGroup
	for i := range writers {
		st := mustLoad(t)
		wg.Add(1)
		go func() {
			defer wg.Done()
			st.Sessions = append([]Session{{SessionID: fmt.Sprintf("chat-%d", i), UpdatedAt: fmt.Sprintf("2026-12-15T10:00:%02dZ", i)}}, st.Sessions...)
			if err := Save(&st); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if got := mustLoad(t); len(got.Sessions) != writers {
		t.Fatalf("lost chats: %d of %d kept: %+v", len(got.Sessions), writers, got.Sessions)
	}
}

func TestDeletedSessionTombstoneSurvivesMerge(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	first := signedIn(t, "sess", "v1")
	first.CurrentSession = "chat-a"
	first.Sessions = []Session{
		{SessionID: "chat-a", Title: "A", UpdatedAt: "2026-12-15T12:00:00Z"},
		{SessionID: "chat-b", Title: "B", UpdatedAt: "2026-12-15T11:00:00Z"},
	}
	mustSave(t, &first)
	stale := mustLoad(t)

	deleter := mustLoad(t)
	deleter.MarkSessionDeleted("chat-a")
	mustSave(t, &deleter)

	got := mustLoad(t)
	if len(got.Sessions) != 1 || got.Sessions[0].SessionID != "chat-b" {
		t.Fatalf("deleted session still present after save: %+v", got.Sessions)
	}
	if got.CurrentSession != "" || !got.CurrentSessionCleared {
		t.Fatalf("current session not cleared persistently: current=%q cleared=%v", got.CurrentSession, got.CurrentSessionCleared)
	}
	if !containsString(got.DeletedSessions, "chat-a") {
		t.Fatalf("tombstone was not persisted: %v", got.DeletedSessions)
	}

	// A stale process that loaded the old list must not resurrect the chat or
	// restore its current session.
	if err := Save(&stale); err != nil {
		t.Fatal(err)
	}
	got = mustLoad(t)
	if len(got.Sessions) != 1 || got.Sessions[0].SessionID != "chat-b" {
		t.Fatalf("stale save resurrected deleted session: %+v", got.Sessions)
	}
	if got.CurrentSession != "" {
		t.Fatalf("stale save restored deleted current session: %q", got.CurrentSession)
	}
}

func TestExplicitClearCurrentSurvivesStaleSave(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	first := signedIn(t, "sess", "v1")
	first.CurrentSession = "chat-a"
	first.Sessions = []Session{{SessionID: "chat-a", UpdatedAt: "2026-12-15T12:00:00Z"}}
	mustSave(t, &first)
	stale := mustLoad(t)

	clearer := mustLoad(t)
	clearer.ClearCurrentSession()
	mustSave(t, &clearer)
	if got := mustLoad(t); got.CurrentSession != "" || !got.CurrentSessionCleared {
		t.Fatalf("clear did not persist: current=%q cleared=%v", got.CurrentSession, got.CurrentSessionCleared)
	}

	if err := Save(&stale); err != nil {
		t.Fatal(err)
	}
	if got := mustLoad(t); got.CurrentSession != "" {
		t.Fatalf("stale save restored explicitly cleared current session: %q", got.CurrentSession)
	}
}

func TestMergeSessionsNewestWinsAndCaps(t *testing.T) {
	ours := []Session{{SessionID: "a", Title: "", UpdatedAt: "2026-12-15T12:00:00Z"}}
	theirs := []Session{{SessionID: "a", Title: "Named", UpdatedAt: "2026-12-15T11:00:00Z"}, {SessionID: "b", UpdatedAt: "2026-12-15T13:00:00Z"}}
	got := mergeSessions(ours, theirs)
	if len(got) != 2 || got[0].SessionID != "b" || got[1].Title != "Named" || got[1].UpdatedAt != "2026-12-15T12:00:00Z" {
		t.Fatalf("merge = %+v", got)
	}
	var many []Session
	for i := range MaxSessions + 10 {
		many = append(many, Session{SessionID: fmt.Sprint(i), UpdatedAt: fmt.Sprintf("2026-01-01T00:%02d:00Z", i%60)})
	}
	if got := mergeSessions(many, nil); len(got) != MaxSessions {
		t.Fatalf("cap: %d", len(got))
	}
}
