package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"time"

	"github.com/Furtsy/musechat/internal/accounts"
	"github.com/Furtsy/musechat/internal/agent"
	"github.com/Furtsy/musechat/internal/browser"
	"github.com/Furtsy/musechat/internal/config"
	"github.com/Furtsy/musechat/internal/hatch"
	"github.com/Furtsy/musechat/internal/httpx"
	"github.com/Furtsy/musechat/internal/state"
	"github.com/Furtsy/musechat/internal/textutil"
)

const (
	statusInfo = "INFO"
	statusPass = "PASS"
	statusWarn = "WARN"
	statusFail = "FAIL"

	onlineTimeout = 5 * time.Second

	authenticatedName    = "authenticated"
	authenticatedURL     = "https://muse.ai/api/auth/check"
	authenticatedTimeout = 8 * time.Second
)

// onlineURL is a variable so tests can point doctor --online at a local server.
var onlineURL = "https://muse.ai/"

// check is one doctor line. Detail never holds tokens or cookie values.
type check struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Detail string `json:"detail"`
	Fix    string `json:"fix,omitempty"`
}

type doctorReport struct {
	Version string  `json:"version"`
	OS      string  `json:"os"`
	Arch    string  `json:"arch"`
	Go      string  `json:"go"`
	Checks  []check `json:"checks"`
}

func doctorCommand(f flags) (int, error) {
	report := buildReportWithProxy(f.has("online"), f.cfg.Proxy)
	if f.has("json") {
		printJSON(report)
	} else {
		printReport(report)
	}
	authFailed, otherFailed := false, false
	for _, c := range report.Checks {
		if c.Status != statusFail {
			continue
		}
		if c.Name == authenticatedName {
			authFailed = true
		} else {
			otherFailed = true
		}
	}
	if authFailed {
		return exitAuth, nil
	}
	if otherFailed {
		return exitRuntime, nil
	}
	return exitOK, nil
}

func buildReportWithProxy(online bool, proxy string) doctorReport {
	report := doctorReport{Version: resolvedVersion(), OS: runtime.GOOS, Arch: runtime.GOARCH, Go: runtime.Version()}
	report.Checks = append(report.Checks, buildInfoCheck())
	report.Checks = append(report.Checks, stateChecks(runtime.GOOS)...)
	report.Checks = append(report.Checks, configCheck())
	report.Checks = append(report.Checks, browserChecks(browser.Detect())...)
	report.Checks = append(report.Checks, envCheck("MUSE_BROWSER"), envCheck("MUSE_STATE_DIR"), agentCheck(), museOnPathCheck(exec.LookPath))
	if online {
		if client, err := onlineClient(onlineTimeout, proxy); err != nil {
			report.Checks = append(report.Checks, check{Name: "muse.ai", Status: statusFail, Detail: err.Error()})
		} else {
			report.Checks = append(report.Checks, onlineCheck(client, onlineURL))
		}
		report.Checks = append(report.Checks, authenticatedCheckWithProxy(authenticatedProbe, proxy))
	}
	return report
}

// onlineClient builds the HEAD client for doctor --online, honoring the
// config.toml proxy when one is set. Without a proxy the environment variables
// (HTTPS_PROXY and friends) still apply through the default transport.
func onlineClient(timeout time.Duration, proxy string) (*http.Client, error) {
	client := &http.Client{Timeout: timeout}
	if proxy == "" {
		return client, nil
	}
	transport, err := httpx.ProxyTransport(proxy)
	if err != nil {
		return nil, err
	}
	client.Transport = transport
	return client, nil
}

// configCheck reports the optional config file without printing any secret.
func configCheck() check {
	path, err := config.Path()
	if err != nil {
		return check{Name: "config", Status: statusWarn, Detail: err.Error()}
	}
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return check{Name: "config", Status: statusInfo, Detail: "not found; using defaults (" + path + ")"}
	}
	cfg, err := config.LoadFrom(path)
	if err != nil {
		return check{Name: "config", Status: statusFail, Detail: err.Error(), Fix: "fix or remove " + path}
	}
	detail := "loaded " + path
	if cfg.Proxy != "" {
		detail += "; proxy " + config.RedactProxy(cfg.Proxy)
	}
	if cfg.RequestTimeout != "" {
		detail += "; timeout " + cfg.RequestTimeout
	}
	return check{Name: "config", Status: statusPass, Detail: detail}
}

func printReport(report doctorReport) {
	_, _ = fmt.Fprintf(os.Stdout, "musechat %s  %s/%s  %s\n", report.Version, report.OS, report.Arch, report.Go)
	for _, c := range report.Checks {
		_, _ = fmt.Fprintf(os.Stdout, "%-4s  %-14s %s\n", c.Status, textutil.Safe(c.Name), textutil.Safe(c.Detail))
		if c.Fix != "" {
			_, _ = fmt.Fprintf(os.Stdout, "      fix: %s\n", textutil.Safe(c.Fix))
		}
	}
}

func buildInfoCheck() check {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return check{Name: "build", Status: statusInfo, Detail: "no build info embedded"}
	}
	detail := info.Main.Path + " " + info.Main.Version
	for _, setting := range info.Settings {
		if setting.Key == "vcs.revision" && len(setting.Value) >= 12 {
			detail += " (" + setting.Value[:12] + ")"
		}
	}
	return check{Name: "build", Status: statusInfo, Detail: detail}
}

// museOnPathCheck reports another executable named "muse" on PATH. It is
// informational: musechat installs under its own name and never shadows it.
func museOnPathCheck(lookPath func(string) (string, error)) check {
	path, err := lookPath("muse")
	if err != nil || path == "" {
		return check{Name: "muse on PATH", Status: statusInfo, Detail: "no other `muse` command found"}
	}
	return check{Name: "muse on PATH", Status: statusInfo,
		Detail: path + " is likely Meta's Muse Code; musechat does not conflict with it"}
}

func envCheck(name string) check {
	detail := "not set"
	if os.Getenv(name) != "" {
		detail = "set"
	}
	return check{Name: name, Status: statusInfo, Detail: detail}
}

// agentCheck is the doctor line for the experimental agent.
func agentCheck() check {
	detail := "experimental `musechat agent`: notice not accepted yet"
	if agent.HasConsent(state.Dir()) {
		detail = "experimental `musechat agent`: notice accepted"
	}
	return check{Name: "agent", Status: statusInfo, Detail: detail}
}

func stateChecks(goos string) []check {
	file := state.Path()
	if file == "" {
		return []check{{Name: "state dir", Status: statusFail, Detail: "cannot determine a state directory",
			Fix: "set MUSE_STATE_DIR to an absolute path"}}
	}
	dir := filepath.Dir(file)
	checks := []check{permCheck("state dir", dir, 0o700, goos)}
	if _, err := os.Stat(file); err == nil {
		checks = append(checks, permCheck("state file", file, 0o600, goos))
	}
	return append(checks, sessionCheck(), accountsCheck())
}

// permCheck verifies that path exists and, on POSIX, is private to the user.
func permCheck(name, path string, want fs.FileMode, goos string) check {
	info, err := os.Stat(path)
	if err != nil {
		return check{Name: name, Status: statusInfo, Detail: path + " (not created yet; made on first login)"}
	}
	mode := info.Mode().Perm()
	if goos == "windows" {
		return check{Name: name, Status: statusPass, Detail: path}
	}
	detail := fmt.Sprintf("%s (%04o)", path, mode)
	if mode&0o077 != 0 {
		return check{Name: name, Status: statusWarn, Detail: detail, Fix: fmt.Sprintf("chmod %o %q", want, path)}
	}
	return check{Name: name, Status: statusPass, Detail: detail}
}

func sessionCheck() check {
	st, err := state.Load()
	switch {
	case err != nil:
		return check{Name: "session", Status: statusFail, Detail: err.Error(),
			Fix: "delete the damaged state file, then run `musechat login`"}
	case !st.LoggedIn():
		return check{Name: "session", Status: statusWarn, Detail: "no session saved", Fix: "musechat login"}
	}
	return check{Name: "session", Status: statusPass, Detail: "session saved"}
}

func accountsCheck() check {
	list, err := accounts.List()
	if err != nil {
		return check{Name: "accounts", Status: statusWarn, Detail: err.Error(), Fix: "musechat account list"}
	}
	return check{Name: "accounts", Status: statusInfo, Detail: fmt.Sprintf("%d saved", len(list))}
}

func browserChecks(d browser.Detection) []check {
	chromium := check{Name: "chromium", Status: statusInfo, Detail: "none found; set MUSE_BROWSER to use one"}
	if d.Chromium != "" {
		chromium = check{Name: "chromium", Status: statusPass, Detail: filepath.Base(d.Chromium)}
	}
	firefox := check{Name: "firefox", Status: statusInfo, Detail: "no profile found"}
	switch {
	case d.Firefox && d.SQLite:
		firefox = check{Name: "firefox", Status: statusPass, Detail: "profile and sqlite3 found"}
	case d.Firefox:
		detail := "profile found but sqlite3 is missing"
		if d.SQLiteNote != "" {
			detail = "profile found but sqlite3 is unusable: " + d.SQLiteNote
		}
		firefox = check{Name: "firefox", Status: statusWarn, Detail: detail,
			Fix: "install or upgrade sqlite3 (3.33 or newer): apt install sqlite3 | brew install sqlite | winget install SQLite.SQLite"}
	}
	return []check{chromium, firefox}
}

// onlineCheck reports whether url answers over HTTPS. Any HTTP answer below
// 500 counts as reachable, since muse.ai may redirect or demand a sign-in.
func onlineCheck(client *http.Client, url string) check {
	ctx, cancel := context.WithTimeout(context.Background(), client.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, url, nil)
	if err != nil {
		return check{Name: "muse.ai", Status: statusFail, Detail: err.Error()}
	}
	resp, err := client.Do(req)
	if err != nil {
		return check{Name: "muse.ai", Status: statusFail, Detail: "not reachable: " + err.Error(),
			Fix: "check your network, proxy (HTTPS_PROXY) or firewall, then run `musechat doctor --online`"}
	}
	_ = resp.Body.Close()
	if resp.StatusCode >= http.StatusInternalServerError {
		return check{Name: "muse.ai", Status: statusWarn, Detail: fmt.Sprintf("HTTP %d", resp.StatusCode),
			Fix: "muse.ai is failing; retry later with `musechat doctor --online`"}
	}
	return check{Name: "muse.ai", Status: statusPass, Detail: fmt.Sprintf("reachable (HTTP %d)", resp.StatusCode)}
}

// sessionProbe checks the saved Muse session and returns a short success
// detail. Errors are classified by authenticatedCheckWithProxy and their text is never
// shown, so a probe cannot leak credentials through an error message.
type sessionProbe func(context.Context) (string, error)

// authenticatedProbe is nil in production, where authenticatedCheckWithProxy uses the
// real probe with the state it already loaded. Tests may replace it with a
// fake, or call authenticatedCheckWithProxy directly with their own probe.
var authenticatedProbe sessionProbe

// authenticatedCheckWithProxy reports whether the saved session still
// authenticates against Muse, applying the config.toml proxy to the real probe.
// It runs only for doctor --online, never saves
// state, and never includes credentials or response bodies in the report.
func authenticatedCheckWithProxy(probe sessionProbe, proxy string) check {
	st, err := state.Load()
	if err != nil || !st.LoggedIn() {
		return check{Name: authenticatedName, Status: statusWarn, Detail: "not signed in; run `musechat login`"}
	}
	if probe == nil {
		probe = func(ctx context.Context) (string, error) { return probeMuseSessionWithProxy(ctx, st, proxy) }
	}
	ctx, cancel := context.WithTimeout(context.Background(), authenticatedTimeout)
	defer cancel()
	detail, err := probe(ctx)
	if err == nil {
		if detail == "" {
			detail = "session valid"
		}
		return check{Name: authenticatedName, Status: statusPass, Detail: detail}
	}
	if hatch.IsAuth(err) {
		return check{Name: authenticatedName, Status: statusFail, Detail: "session rejected", Fix: "musechat login"}
	}
	if isOfflineOrTimeout(err) || ctx.Err() != nil {
		return check{Name: authenticatedName, Status: statusWarn, Detail: "offline or timed out",
			Fix: "check your network, proxy (HTTPS_PROXY) or firewall, then retry `musechat doctor --online`"}
	}
	return check{Name: authenticatedName, Status: statusWarn, Detail: "session probe failed",
		Fix: "retry `musechat doctor --online`"}
}

func isOfflineOrTimeout(err error) bool {
	var timeout interface{ Timeout() bool }
	if errors.As(err, &timeout) && timeout.Timeout() {
		return true
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr)
}

func probeMuseSessionWithProxy(ctx context.Context, st state.State, proxy string) (string, error) {
	client, err := newProxyHTTPClient(st.Cookies, st.AccessToken, proxy)
	if err != nil {
		return "", err
	}
	resp, err := client.JSONContext(ctx, http.MethodPost, authenticatedURL, nil, httpx.APIHeaders(), 0)
	if err != nil {
		return "", err
	}
	if resp.Status == http.StatusUnauthorized || resp.Status == http.StatusForbidden {
		return "", &hatch.HTTPError{Status: resp.Status, Method: http.MethodPost, Path: "/api/auth/check"}
	}
	if !resp.OK {
		return "", fmt.Errorf("session check returned HTTP %d", resp.Status)
	}
	if body, ok := resp.Data.(map[string]any); ok {
		if allowed, present := body["ok"].(bool); present && !allowed {
			return "", hatch.ErrSessionInvalid
		}
	} else if strings.TrimSpace(resp.Text) != "" {
		return "", errors.New("session check returned an unexpected response")
	}
	return "session valid", nil
}
