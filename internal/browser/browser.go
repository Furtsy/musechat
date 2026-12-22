// Package browser starts a real Chromium-based browser (Chrome, Edge, Brave,
// Vivaldi, Opera or Chromium), preferring the user's default browser when it is
// one of them, waits for the user to sign in to muse.ai, and reads the
// resulting session cookies over the Chrome DevTools Protocol. Firefox sessions
// are read from the profile instead. This avoids the native-OTP admission restriction without
// asking the user to copy a cookie by hand.
package browser

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/gorilla/websocket"

	"github.com/Furtsy/musechat/internal/httpx"
	"github.com/Furtsy/musechat/internal/state"
)

const (
	pollInterval          = 2 * time.Second
	loginTimeout          = 5 * time.Minute
	devtoolsStartTimeout  = 25 * time.Second
	cdpWriteTimeout       = 10 * time.Second
	cdpReadTimeout        = 15 * time.Second
	browserExitWaitDelay  = 2 * time.Second
	maxPendingOutputBytes = 64 << 10
)

var devtoolsLine = regexp.MustCompile(`DevTools listening on (ws://[^\s]+)`)

type cdpRequest struct {
	ID     int    `json:"id"`
	Method string `json:"method"`
}

type cdpResponse struct {
	ID     int             `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// cdpCall sends one parameterless command. Only one call is ever in flight, so
// a fixed request id is enough to pick the reply out of the event stream.
func cdpCall(conn *websocket.Conn, method string) (json.RawMessage, error) {
	_ = conn.SetWriteDeadline(time.Now().Add(cdpWriteTimeout))
	if err := conn.WriteJSON(cdpRequest{ID: 1, Method: method}); err != nil {
		return nil, err
	}
	_ = conn.SetWriteDeadline(time.Time{})
	_ = conn.SetReadDeadline(time.Now().Add(cdpReadTimeout))
	defer func() { _ = conn.SetReadDeadline(time.Time{}) }()
	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			return nil, err
		}
		var response cdpResponse
		if err := json.Unmarshal(data, &response); err != nil || response.ID != 1 {
			continue
		}
		if response.Error != nil {
			return nil, errors.New(response.Error.Message)
		}
		return response.Result, nil
	}
}

// cookie is a browser cookie row. Domain is the cookie's domain or host.
type cookie struct {
	Name   string `json:"name"`
	Value  string `json:"value"`
	Domain string `json:"domain"`
}

// filterMuseCookies keeps only the session cookie the CLI needs from muse.ai.
// Browser cookie stores also contain analytics and unrelated account cookies;
// storing them would copy far more credentials than the client uses.
func filterMuseCookies(cookies []cookie) map[string]string {
	out := map[string]string{}
	for _, item := range cookies {
		if item.Name == "hatch_sess" && httpx.IsMuseDomain(item.Domain) && item.Value != "" {
			out[item.Name] = item.Value
		}
	}
	return out
}

func museCookies(conn *websocket.Conn) (map[string]string, error) {
	result, err := cdpCall(conn, "Storage.getCookies")
	if err != nil {
		return nil, err
	}
	var payload struct {
		Cookies []cookie `json:"cookies"`
	}
	if err := json.Unmarshal(result, &payload); err != nil {
		return nil, err
	}
	return filterMuseCookies(payload.Cookies), nil
}

// devtoolsWatcher is the browser's stdout/stderr. It finds the "DevTools
// listening on" line without a pipe, so cmd.Wait can reap the process safely.
type devtoolsWatcher struct {
	urls    chan string
	pending []byte
}

func newDevtoolsWatcher() *devtoolsWatcher {
	return &devtoolsWatcher{urls: make(chan string, 1)}
}

func (w *devtoolsWatcher) Write(p []byte) (int, error) {
	w.pending = append(w.pending, p...)
	for {
		end := bytes.IndexByte(w.pending, '\n')
		if end < 0 {
			break
		}
		w.scan(w.pending[:end])
		w.pending = w.pending[end+1:]
	}
	if len(w.pending) > maxPendingOutputBytes {
		w.pending = nil
	}
	return len(p), nil
}

func (w *devtoolsWatcher) scan(line []byte) {
	if match := devtoolsLine.FindSubmatch(line); len(match) == 2 {
		select {
		case w.urls <- string(match[1]):
		default:
		}
	}
}

// ShutdownSignals are the signals that stop a sign-in. SIGTERM (systemd, docker
// stop, kill) and SIGHUP (a closed terminal) must clean up like Ctrl-C does:
// the spawned browser is killed and its temporary profile removed.
var ShutdownSignals = []os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP}

// NotifyContext returns a context cancelled by any of ShutdownSignals.
func NotifyContext(parent context.Context) (context.Context, context.CancelFunc) {
	return signal.NotifyContext(parent, ShutdownSignals...)
}

// route names how sign-in will read the session: "firefox" (profile cookies)
// or "chromium" (a fresh browser driven over DevTools).
type route struct {
	kind   string
	notice string // shown to the user when the route is a fallback
}

// chooseRoute picks the sign-in route from what the machine offers. def is the
// default browser ("firefox", "safari", "chromium" or "" when unknown). An
// existing Firefox profile never makes Firefox the default: it only decides
// when the default is unknown and no Chromium-based browser is installed.
func chooseRoute(def string, firefoxProfile, chromiumOK bool, sqliteErr error) (route, error) {
	useFirefox := def == "firefox" || (def == "" && !chromiumOK && firefoxProfile)
	switch {
	case useFirefox && sqliteErr == nil:
		return route{kind: "firefox"}, nil
	case useFirefox && chromiumOK:
		return route{kind: "chromium", notice: "Firefox cookies cannot be read (" + sqliteErr.Error() + "); using a Chromium-based browser instead."}, nil
	case useFirefox:
		return route{}, sqliteErr
	case def == "safari" && chromiumOK:
		return route{kind: "chromium", notice: "Safari does not expose its session to the CLI; using a Chromium-based browser instead."}, nil
	case def == "safari" && firefoxProfile && sqliteErr == nil:
		return route{kind: "firefox", notice: "Safari does not expose its session to the CLI; using Firefox instead."}, nil
	case def == "safari":
		return route{}, errors.New("Safari does not expose its session to the CLI; install Chrome, Edge, Brave or Firefox, or use --cookie-stdin") //nolint:staticcheck // Safari is a product name
	}
	return route{kind: "chromium"}, nil
}

func currentRoute() (route, error) {
	chromium, _ := findExecutable()
	return chooseRoute(defaultBrowser(), firefoxProfileExists(), chromium != "", probeSQLite().err)
}

// Login uses the default browser when it can read cookies automatically.
func Login(ctx context.Context, log func(string)) (map[string]string, error) {
	if log == nil {
		log = func(string) {}
	}
	ctx, stop := NotifyContext(ctx)
	defer stop()
	choice, err := currentRoute()
	if err != nil {
		return nil, err
	}
	if choice.notice != "" {
		log(choice.notice)
	}
	if choice.kind == "firefox" {
		return firefoxLogin(ctx, log)
	}
	return chromiumLogin(ctx, log)
}

const (
	profilePrefix     = "muse-browser-"
	firefoxCopyPrefix = "muse-firefox-"
	staleProfile      = time.Hour
)

// profileBase is where temporary browser profiles live: under the private
// state directory rather than /tmp, because Snap Chromium cannot read or clean
// /tmp paths. It falls back to the system temp directory without a state dir.
func profileBase() string {
	dir := state.Dir()
	if dir == "" {
		return os.TempDir()
	}
	base := filepath.Join(dir, "browser")
	if err := os.MkdirAll(base, 0o700); err != nil {
		return os.TempDir()
	}
	_ = os.Chmod(base, 0o700)
	return base
}

// cleanStaleProfiles removes leftover muse-browser-* profiles and
// muse-firefox-* cookie copies that a killed run never cleaned up, once they
// are older than maxAge.
func cleanStaleProfiles(dir string, maxAge time.Duration, now time.Time) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() || (!strings.HasPrefix(name, profilePrefix) && !strings.HasPrefix(name, firefoxCopyPrefix)) {
			continue
		}
		if info, err := entry.Info(); err == nil && now.Sub(info.ModTime()) > maxAge {
			_ = os.RemoveAll(filepath.Join(dir, name))
		}
	}
}

func newProfileDir() (string, error) {
	base := profileBase()
	now := time.Now()
	cleanStaleProfiles(base, staleProfile, now)
	if base != os.TempDir() {
		cleanStaleProfiles(os.TempDir(), staleProfile, now)
	}
	return os.MkdirTemp(base, profilePrefix+"*")
}

func chromiumLogin(ctx context.Context, log func(string)) (map[string]string, error) {
	executable, err := findExecutable()
	if err != nil {
		return nil, err
	}
	profileDir, err := newProfileDir()
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(profileDir) }()

	watcher := newDevtoolsWatcher()
	cmd, exited, err := startChromium(executable, profileDir, watcher)
	if err != nil {
		return nil, err
	}
	defer func() {
		_ = cmd.Process.Kill()
		<-exited
	}()

	devtoolsURL, err := awaitDevtoolsURL(ctx, watcher, exited)
	if err != nil {
		return nil, err
	}
	conn, _, err := websocket.DefaultDialer.DialContext(ctx, devtoolsURL, nil) //nolint:bodyclose // gorilla swaps the handshake body for an empty reader on success
	if err != nil {
		return nil, fmt.Errorf("cannot connect to the browser DevTools endpoint: %w", err)
	}
	defer func() { _ = conn.Close() }()

	log("Browser opened. Sign in to muse.ai; waiting for the session...")
	return waitForSession(ctx, conn, exited, pollInterval, loginTimeout)
}

// startChromium launches the browser on muse.ai with a throwaway profile. The
// returned channel closes when the browser process exits.
func startChromium(executable, profileDir string, watcher *devtoolsWatcher) (*exec.Cmd, <-chan struct{}, error) {
	cmd := exec.Command(executable,
		"--remote-debugging-port=0",
		"--user-data-dir="+profileDir,
		"--no-first-run",
		"--no-default-browser-check",
		"https://muse.ai/")
	cmd.Stdout, cmd.Stderr = watcher, watcher
	cmd.WaitDelay = browserExitWaitDelay
	if err := cmd.Start(); err != nil {
		return nil, nil, fmt.Errorf("cannot start browser: %w", err)
	}
	exited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(exited)
	}()
	return cmd, exited, nil
}

// awaitDevtoolsURL waits for the browser to print its DevTools endpoint.
func awaitDevtoolsURL(ctx context.Context, watcher *devtoolsWatcher, exited <-chan struct{}) (string, error) {
	select {
	case url := <-watcher.urls:
		return url, nil
	case <-exited:
		return "", errors.New("the browser exited before exposing a DevTools endpoint")
	case <-time.After(devtoolsStartTimeout):
		return "", errors.New("the browser did not expose a DevTools endpoint")
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// waitForSession polls the browser's cookies until hatch_sess appears. It gives
// up at once when the DevTools connection fails or the browser exits.
func waitForSession(ctx context.Context, conn *websocket.Conn, exited <-chan struct{}, interval, timeout time.Duration) (map[string]string, error) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for {
		cookies, err := museCookies(conn)
		if err != nil {
			// A failed read leaves a websocket unusable, so retrying cannot help.
			return nil, fmt.Errorf("lost the browser DevTools connection: %w", err)
		}
		if cookies["hatch_sess"] != "" {
			return cookies, nil
		}
		select {
		case <-ticker.C:
		case <-exited:
			return nil, errors.New("the browser was closed before a Muse login completed")
		case <-deadline.C:
			return nil, errors.New("timed out waiting for a Muse login in the browser")
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}
