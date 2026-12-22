package browser

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// dialTestServer starts a DevTools stand-in running handle on each connection
// and returns a client connection to it.
func dialTestServer(t *testing.T, handle func(*websocket.Conn)) *websocket.Conn {
	t.Helper()
	upgrader := websocket.Upgrader{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		handle(conn)
	}))
	t.Cleanup(server.Close)
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil) //nolint:bodyclose // gorilla swaps the handshake body for an empty reader on success
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func replyCookies(conn *websocket.Conn, body string) bool {
	if _, _, err := conn.ReadMessage(); err != nil {
		return false
	}
	return conn.WriteMessage(websocket.TextMessage, []byte(`{"id":1,"result":{"cookies":`+body+`}}`)) == nil
}

func TestWaitForSessionReturnsCookies(t *testing.T) {
	conn := dialTestServer(t, func(c *websocket.Conn) {
		replyCookies(c, `[{"name":"hatch_sess","value":"v","domain":".muse.ai"},{"name":"x","value":"y","domain":"evil.test"}]`)
	})
	cookies, err := waitForSession(context.Background(), conn, make(chan struct{}), time.Millisecond, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if cookies["hatch_sess"] != "v" || len(cookies) != 1 {
		t.Fatalf("cookies = %#v", cookies)
	}
}

func TestWaitForSessionStopsWhenConnectionCloses(t *testing.T) {
	conn := dialTestServer(t, func(c *websocket.Conn) {
		_, _, _ = c.ReadMessage() // drop the connection without replying
	})
	start := time.Now()
	_, err := waitForSession(context.Background(), conn, make(chan struct{}), time.Millisecond, time.Minute)
	if err == nil {
		t.Fatal("expected an error")
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("polling continued for %v after the connection closed", elapsed)
	}
}

func TestWaitForSessionStopsWhenBrowserExits(t *testing.T) {
	conn := dialTestServer(t, func(c *websocket.Conn) {
		for replyCookies(c, `[]`) {
		}
	})
	exited := make(chan struct{})
	close(exited)
	start := time.Now()
	_, err := waitForSession(context.Background(), conn, exited, time.Hour, time.Minute)
	if err == nil || !strings.Contains(err.Error(), "closed") {
		t.Fatalf("err = %v", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("did not stop promptly after the browser exited")
	}
}

func TestDevtoolsWatcherFindsURLAcrossWrites(t *testing.T) {
	w := newDevtoolsWatcher()
	_, _ = w.Write([]byte("noise\nDevTools listening on ws://127.0.0.1:9"))
	_, _ = w.Write([]byte("222/devtools/browser/abc\nmore\n"))
	select {
	case got := <-w.urls:
		if got != "ws://127.0.0.1:9222/devtools/browser/abc" {
			t.Fatalf("url = %q", got)
		}
	default:
		t.Fatal("no DevTools URL found")
	}
}

func TestFilterMuseCookies(t *testing.T) {
	got := filterMuseCookies([]cookie{
		{Name: "hatch_sess", Value: "1", Domain: ".muse.ai"},
		{Name: "analytics", Value: "2", Domain: "www.muse.ai"},
		{Name: "hatch_sess", Value: "3", Domain: "notmuse.ai"},
		{Name: "hatch_sess", Value: "", Domain: "muse.ai"},
		{Name: "", Value: "5", Domain: "muse.ai"},
	})
	if len(got) != 1 || got["hatch_sess"] != "1" {
		t.Fatalf("cookies = %#v", got)
	}
}

func TestCDPCallReturnsDevtoolsError(t *testing.T) {
	conn := dialTestServer(t, func(c *websocket.Conn) {
		if _, _, err := c.ReadMessage(); err != nil {
			return
		}
		_ = c.WriteMessage(websocket.TextMessage, []byte(`{"id":1,"error":{"message":"boom"}}`))
	})

	_, err := cdpCall(conn, "Storage.getCookies")

	if err == nil || err.Error() != "boom" {
		t.Fatalf("err = %v", err)
	}
}

func TestCDPCallSkipsInvalidAndUnrelatedMessages(t *testing.T) {
	conn := dialTestServer(t, func(c *websocket.Conn) {
		if _, _, err := c.ReadMessage(); err != nil {
			return
		}
		_ = c.WriteMessage(websocket.TextMessage, []byte("not json"))
		_ = c.WriteMessage(websocket.TextMessage, []byte(`{"id":7,"result":{}}`))
		_ = c.WriteMessage(websocket.TextMessage, []byte(`{"id":1,"result":{"ok":true}}`))
	})

	result, err := cdpCall(conn, "Storage.getCookies")

	if err != nil {
		t.Fatal(err)
	}
	if string(result) != `{"ok":true}` {
		t.Fatalf("result = %s", result)
	}
}

func TestCDPCallFailsOnClosedConnection(t *testing.T) {
	conn := dialTestServer(t, func(c *websocket.Conn) {
		_, _, _ = c.ReadMessage()
	})
	_ = conn.Close()

	if _, err := cdpCall(conn, "Storage.getCookies"); err == nil {
		t.Fatal("expected a write error on a closed connection")
	}
}

func TestMuseCookiesRejectsMalformedResult(t *testing.T) {
	conn := dialTestServer(t, func(c *websocket.Conn) {
		if _, _, err := c.ReadMessage(); err != nil {
			return
		}
		_ = c.WriteMessage(websocket.TextMessage, []byte(`{"id":1,"result":"not-cookies"}`))
	})

	if _, err := museCookies(conn); err == nil {
		t.Fatal("expected a parse error")
	}
}

func TestDevtoolsWatcherDropsOverflowingPendingOutput(t *testing.T) {
	w := newDevtoolsWatcher()
	input := bytes.Repeat([]byte("x"), maxPendingOutputBytes+1)

	n, err := w.Write(input)

	if err != nil || n != len(input) {
		t.Fatalf("Write = %d, %v", n, err)
	}
	if len(w.pending) != 0 {
		t.Fatalf("pending = %d bytes, want it dropped", len(w.pending))
	}
	_, _ = w.Write([]byte("DevTools listening on ws://127.0.0.1:1/devtools/browser/z\n"))
	select {
	case got := <-w.urls:
		if got != "ws://127.0.0.1:1/devtools/browser/z" {
			t.Fatalf("url = %q", got)
		}
	default:
		t.Fatal("no DevTools URL found after the overflow was dropped")
	}
}

func TestWaitForSessionIgnoresUnrelatedCookies(t *testing.T) {
	conn := dialTestServer(t, func(c *websocket.Conn) {
		if !replyCookies(c, `[{"name":"x","value":"1","domain":"muse.ai"}]`) {
			return
		}
		replyCookies(c, `[{"name":"hatch_sess","value":"v","domain":".muse.ai"}]`)
	})
	var logs []string

	cookies, err := waitForSession(context.Background(), conn, make(chan struct{}), time.Millisecond, time.Minute)

	if err != nil || cookies["hatch_sess"] != "v" {
		t.Fatalf("cookies = %v, err = %v", cookies, err)
	}
	if len(logs) != 0 {
		t.Fatalf("unrelated cookies must not be logged or stored: %v", logs)
	}
}

func TestWaitForSessionTimesOut(t *testing.T) {
	conn := dialTestServer(t, func(c *websocket.Conn) {
		for replyCookies(c, `[]`) {
		}
	})

	_, err := waitForSession(context.Background(), conn, make(chan struct{}), time.Millisecond, 50*time.Millisecond)

	if err == nil || !strings.Contains(err.Error(), "timed out waiting for a Muse login") {
		t.Fatalf("err = %v", err)
	}
}

func TestWaitForSessionHonorsContextCancellation(t *testing.T) {
	conn := dialTestServer(t, func(c *websocket.Conn) {
		for replyCookies(c, `[]`) {
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := waitForSession(ctx, conn, make(chan struct{}), time.Hour, time.Minute)

	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func TestAwaitDevtoolsURLReturnsPublishedURL(t *testing.T) {
	watcher := newDevtoolsWatcher()
	watcher.urls <- "ws://127.0.0.1:9222/devtools/browser/test"

	got, err := awaitDevtoolsURL(context.Background(), watcher, make(chan struct{}))

	if err != nil || got != "ws://127.0.0.1:9222/devtools/browser/test" {
		t.Fatalf("url = %q, err = %v", got, err)
	}
}

func TestAwaitDevtoolsURLReportsEarlyExit(t *testing.T) {
	exited := make(chan struct{})
	close(exited)

	_, err := awaitDevtoolsURL(context.Background(), newDevtoolsWatcher(), exited)

	if err == nil || !strings.Contains(err.Error(), "exited before exposing") {
		t.Fatalf("err = %v", err)
	}
}

func TestAwaitDevtoolsURLHonorsContextCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := awaitDevtoolsURL(ctx, newDevtoolsWatcher(), make(chan struct{}))

	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func TestStartChromiumReportsStartFailure(t *testing.T) {
	_, _, err := startChromium(filepath.Join(t.TempDir(), "missing-browser"), t.TempDir(), newDevtoolsWatcher())

	if err == nil || !strings.Contains(err.Error(), "cannot start browser") {
		t.Fatalf("err = %v", err)
	}
}

func TestStartChromiumReapsStandInExecutable(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	watcher := newDevtoolsWatcher()

	cmd, exited, err := startChromium(executable, t.TempDir(), watcher)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill() }()

	select {
	case <-exited:
	case <-time.After(15 * time.Second):
		t.Fatal("stand-in browser did not exit")
	}
	if _, err := awaitDevtoolsURL(context.Background(), watcher, exited); err == nil || !strings.Contains(err.Error(), "exited before exposing") {
		t.Fatalf("err = %v", err)
	}
}

func TestProfileBaseFallsBackWhenStateDirIsAFile(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "state-file")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MUSE_STATE_DIR", blocker)

	if got := profileBase(); got != os.TempDir() {
		t.Fatalf("profileBase = %q, want %q", got, os.TempDir())
	}
}
