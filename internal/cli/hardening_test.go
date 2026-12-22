package cli

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Furtsy/musechat/internal/accounts"
	"github.com/Furtsy/musechat/internal/chat"
	"github.com/Furtsy/musechat/internal/state"
)

func TestCompleteChatsSkipsUnsafeIDs(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	if err := state.Save(&state.State{Sessions: []state.Session{
		{SessionID: "$(calc)", Title: "bad"}, {SessionID: "`id`", Title: "bad"}, {SessionID: "a b", Title: "bad"}, {SessionID: "good-1", Title: "ok"},
	}}); err != nil {
		t.Fatal(err)
	}
	out := captureStdout(t, func() { _ = completeChatsCommand() })
	if out != "good-1\tok\n" {
		t.Fatalf("completions = %q", out)
	}
}

func TestWriteRawResponseSanitisesOnlyTerminals(t *testing.T) {
	body := []byte("{\"a\":\"\x1b]0;pwned\x07\"}\n")
	var terminal, pipe bytes.Buffer
	if err := writeRawResponse(body, "", &terminal, true); err != nil {
		t.Fatal(err)
	}
	if strings.ContainsAny(terminal.String(), "\x1b\x07") {
		t.Errorf("terminal output = %q", terminal.String())
	}
	if err := writeRawResponse(body, "", &pipe, false); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(pipe.Bytes(), body) {
		t.Errorf("piped output = %q", pipe.String())
	}
}

func TestExportProgressSanitisesIDs(t *testing.T) {
	const bad = "x\x1b[2J\ny"
	src := &fakeSource{sessions: []chat.SessionInfo{{SessionID: bad}, {SessionID: bad + "2"}}, failFor: bad}
	var progress bytes.Buffer
	_, _ = runExport(src, exportOptions{dir: t.TempDir(), format: "md", progress: &progress})
	if strings.Contains(progress.String(), "\x1b") || strings.Count(progress.String(), "\n") != 2 {
		t.Fatalf("progress = %q", progress.String())
	}
}

func TestHTMLExportKeepsForeignIndex(t *testing.T) {
	dir := t.TempDir()
	index := filepath.Join(dir, "index.html")
	const foreign = "<!doctype html><title>My site</title>"
	if err := os.WriteFile(index, []byte(foreign), 0o600); err != nil {
		t.Fatal(err)
	}
	opts := exportOptions{dir: dir, format: "html", progress: io.Discard}
	if _, err := runExport(newFake(), opts); err == nil || !strings.Contains(err.Error(), "index.html") {
		t.Fatalf("err = %v, want a refusal naming index.html", err)
	}
	if got, _ := os.ReadFile(index); string(got) != foreign {
		t.Fatalf("foreign index was replaced: %q", got)
	}
	if err := os.Remove(index); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := runExport(newFake(), opts); err != nil {
			t.Fatalf("generated index: %v", err)
		}
	}
}

func TestSearchSkipsSymlinks(t *testing.T) {
	outside, dir := t.TempDir(), t.TempDir()
	writeDoc(t, outside, "secret.md", "2026-01-01T00:00:00Z", "kubernetes\n")
	link := filepath.Join(dir, "link.md")
	if err := os.Symlink(filepath.Join(outside, "secret.md"), link); err != nil {
		// Windows needs a privilege for symlinks but not for junctions.
		if runtime.GOOS != "windows" || exec.Command("cmd", "/c", "mklink", "/J", link, outside).Run() != nil {
			t.Skipf("links unavailable: %v", err)
		}
	}
	q, _ := parseSearchQuery("kubernetes")
	var warn bytes.Buffer
	hits, err := searchDir(dir, q, &warn)
	if err != nil || len(hits) != 0 || warn.Len() != 0 {
		t.Fatalf("hits = %v, err = %v, warnings = %q", hits, err, warn.String())
	}
}

func TestAccountLabelsAreSanitised(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	st := &state.State{ViewerID: "v1", Cookies: map[string]string{sessionCookie: "x"}}
	if err := state.Save(st); err != nil {
		t.Fatal(err)
	}
	if _, err := accounts.EnsureActive("evil\x1b]0;pwned\x07"); err != nil {
		t.Fatal(err)
	}
	out := captureStdout(t, func() {
		for _, rest := range [][]string{{"list"}, {"current"}, {"switch", "1"}, {"remove", "1"}} {
			if err := accountCommand(st, flags{}, rest, painter{}, nil); err != nil {
				t.Errorf("account %v: %v", rest, err)
			}
		}
	})
	if !strings.Contains(out, "evil") || strings.ContainsAny(out, "\x1b\x07") {
		t.Fatalf("output = %q", out)
	}
}

func TestViewerLookupUsesConfiguredProxy(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	var connects atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodConnect {
			connects.Add(1)
		}
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer proxy.Close()
	// The invalid timeout stops the command right after the viewer lookup.
	f, err := parseArgs([]string{"--timeout", "invalid"})
	if err != nil {
		t.Fatal(err)
	}
	f.cfg.Proxy = proxy.URL
	st := &state.State{Cookies: map[string]string{sessionCookie: "x"}}
	if err := defaultCommand(st, f, painter{}, func(string, string) {}); err == nil {
		t.Fatal("invalid timeout was accepted")
	}
	if connects.Load() != 1 {
		t.Fatalf("CONNECT requests = %d, want 1", connects.Load())
	}
}
