package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Furtsy/musechat/internal/browser"
	"github.com/Furtsy/musechat/internal/hatch"
	"github.com/Furtsy/musechat/internal/state"
)

func findCheck(t *testing.T, checks []check, name string) check {
	t.Helper()
	for _, c := range checks {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("no check %q in %#v", name, checks)
	return check{}
}

func TestDoctorNeverPrintsSecrets(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("MUSE_STATE_DIR", dir)
	st := state.Empty()
	st.Cookies["hatch_sess"] = "SECRET-COOKIE-VALUE"
	st.AccessToken = "SECRET-TOKEN-VALUE"
	if err := state.Save(&st); err != nil {
		t.Fatal(err)
	}
	report := buildReport(false)
	var all strings.Builder
	for _, c := range report.Checks {
		all.WriteString(c.Detail + c.Fix)
	}
	if strings.Contains(all.String(), "SECRET") {
		t.Fatalf("report leaks a secret: %s", all.String())
	}
	if c := findCheck(t, report.Checks, "session"); c.Status != statusPass {
		t.Fatalf("session = %#v", c)
	}
}

func TestDoctorWithoutSession(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	c := findCheck(t, buildReport(false).Checks, "session")
	if c.Status != statusWarn || c.Fix != "musechat login" {
		t.Fatalf("session = %#v", c)
	}
}

func TestDoctorReportsEnv(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	t.Setenv("MUSE_BROWSER", "")
	checks := buildReport(false).Checks
	if findCheck(t, checks, "MUSE_BROWSER").Detail != "not set" || findCheck(t, checks, "MUSE_STATE_DIR").Detail != "set" {
		t.Fatalf("env checks wrong: %#v", checks)
	}
}

func TestPermCheck(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permissions")
	}
	dir := filepath.Join(t.TempDir(), "open")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	c := permCheck("state dir", dir, 0o700, "linux")
	if c.Status != statusWarn || !strings.HasPrefix(c.Fix, "chmod 700") {
		t.Fatalf("loose dir = %#v", c)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if c := permCheck("state dir", dir, 0o700, "linux"); c.Status != statusPass {
		t.Fatalf("private dir = %#v", c)
	}
}

func TestPermCheckMissingAndWindows(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "nope")
	if c := permCheck("state dir", missing, 0o700, "linux"); c.Status != statusInfo {
		t.Fatalf("missing = %#v", c)
	}
	if c := permCheck("state dir", t.TempDir(), 0o700, "windows"); c.Status != statusPass {
		t.Fatalf("windows = %#v", c)
	}
}

func TestBrowserChecks(t *testing.T) {
	cases := []struct {
		d       browser.Detection
		chrome  string
		firefox string
	}{
		{browser.Detection{}, statusInfo, statusInfo},
		{browser.Detection{Chromium: "/usr/bin/chromium", Firefox: true, SQLite: true}, statusPass, statusPass},
		{browser.Detection{Firefox: true}, statusInfo, statusWarn},
	}
	for _, tc := range cases {
		checks := browserChecks(tc.d)
		if findCheck(t, checks, "chromium").Status != tc.chrome || findCheck(t, checks, "firefox").Status != tc.firefox {
			t.Errorf("%#v -> %#v", tc.d, checks)
		}
	}
	if c := findCheck(t, browserChecks(browser.Detection{Firefox: true}), "firefox"); c.Fix == "" {
		t.Error("WARN without a fix")
	}
}

func TestOnlineCheck(t *testing.T) {
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	defer ok.Close()
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) }))
	defer bad.Close()
	client := &http.Client{Timeout: time.Second}

	if c := onlineCheck(client, ok.URL); c.Status != statusPass {
		t.Fatalf("ok = %#v", c)
	}
	if c := onlineCheck(client, bad.URL); c.Status != statusWarn || c.Fix == "" {
		t.Fatalf("502 = %#v", c)
	}
	ok.Close()
	if c := onlineCheck(client, ok.URL); c.Status != statusFail || !strings.Contains(c.Fix, "musechat doctor --online") {
		t.Fatalf("closed = %#v", c)
	}
}

func TestDoctorExitCode(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	if code, err := doctorCommand(flags{values: map[string]string{}, bools: map[string]bool{"json": true}}); err != nil || code != exitOK {
		t.Fatalf("got (%d, %v)", code, err)
	}
}

func TestDoctorExitCodeAuthFailureIsAuth(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	freshLogin(t, "viewer-1", "cookie-1")
	online := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	defer online.Close()
	oldURL, oldProbe := onlineURL, authenticatedProbe
	onlineURL = online.URL
	authenticatedProbe = func(context.Context) (string, error) { return "", hatch.ErrSessionInvalid }
	t.Cleanup(func() { onlineURL, authenticatedProbe = oldURL, oldProbe })

	f := flags{values: map[string]string{}, bools: map[string]bool{"online": true, "json": true}}
	code, err := doctorCommand(f)
	if err != nil || code != exitAuth {
		t.Fatalf("doctor --online with rejected session = (%d, %v), want (%d, nil)", code, err, exitAuth)
	}
}

func TestDoctorExitCodeNonAuthFailureIsRuntime(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	if err := os.WriteFile(state.Path(), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	f := flags{values: map[string]string{}, bools: map[string]bool{"json": true}}
	code, err := doctorCommand(f)
	if err != nil || code != exitRuntime || code == exitAuth {
		t.Fatalf("doctor with corrupt state = (%d, %v), want (%d, nil)", code, err, exitRuntime)
	}
}

func TestDoctorOnlineClientsUseConfigProxy(t *testing.T) {
	const proxy = "http://127.0.0.1:8080"
	req, err := http.NewRequest(http.MethodGet, "https://muse.ai/", nil)
	if err != nil {
		t.Fatal(err)
	}
	checkProxy := func(name string, transport http.RoundTripper) {
		t.Helper()
		tr, ok := transport.(*http.Transport)
		if !ok {
			t.Fatalf("%s transport = %T, want *http.Transport", name, transport)
		}
		got, err := tr.Proxy(req)
		if err != nil || got == nil || got.String() != proxy {
			t.Fatalf("%s proxy = %v, %v, want %s", name, got, err, proxy)
		}
	}

	online, err := onlineClient(time.Second, proxy)
	if err != nil {
		t.Fatal(err)
	}
	checkProxy("onlineClient", online.Transport)

	probe, err := newProxyHTTPClient(map[string]string{"hatch_sess": "cookie-1"}, "token-1", proxy)
	if err != nil {
		t.Fatal(err)
	}
	checkProxy("newProxyHTTPClient", probe.Transport)

	plain, err := onlineClient(time.Second, "")
	if err != nil || plain.Transport != nil {
		t.Fatalf("onlineClient without proxy = (%v, %v), want nil transport", plain, err)
	}
	plainProbe, err := newProxyHTTPClient(nil, "", "")
	if err != nil || plainProbe.Transport != nil {
		t.Fatalf("newProxyHTTPClient without proxy = (%v, %v), want nil transport", plainProbe, err)
	}
	if _, err := onlineClient(time.Second, "socks5://127.0.0.1:1080"); err == nil {
		t.Fatal("onlineClient accepted a non-HTTP proxy")
	}
	if _, err := newProxyHTTPClient(nil, "", "socks5://127.0.0.1:1080"); err == nil {
		t.Fatal("newProxyHTTPClient accepted a non-HTTP proxy")
	}
}

func TestMuseOnPathCheck(t *testing.T) {
	found := museOnPathCheck(func(string) (string, error) { return "/usr/local/bin/muse", nil })
	if found.Status != statusInfo || !strings.Contains(found.Detail, "/usr/local/bin/muse") ||
		!strings.Contains(found.Detail, "Meta's Muse Code") || !strings.Contains(found.Detail, "does not conflict") {
		t.Errorf("found = %+v", found)
	}
	missing := museOnPathCheck(func(string) (string, error) { return "", errors.New("not found") })
	if missing.Status != statusInfo || strings.Contains(missing.Detail, "Meta") {
		t.Errorf("missing = %+v", missing)
	}
}

func TestDoctorOnlineOfflinePathSkipsProbe(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	freshLogin(t, "viewer-1", "cookie-1")
	old := authenticatedProbe
	authenticatedProbe = func(context.Context) (string, error) {
		t.Fatal("authenticated probe ran without --online")
		return "", nil
	}
	t.Cleanup(func() { authenticatedProbe = old })

	for _, c := range buildReport(false).Checks {
		if c.Name == authenticatedName {
			t.Fatalf("offline report contains %#v", c)
		}
	}
}

func TestDoctorOnlineAuthenticatedNotSignedIn(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	called := false
	c := authenticatedCheck(func(context.Context) (string, error) {
		called = true
		return "session valid", nil
	})
	if called {
		t.Fatal("probe called without a saved session")
	}
	if c.Name != authenticatedName || c.Status != statusWarn || c.Detail != "not signed in; run `musechat login`" {
		t.Fatalf("check = %#v", c)
	}
}

func TestDoctorOnlineAuthenticatedPass(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	freshLogin(t, "viewer-1", "cookie-1")
	c := authenticatedCheck(func(ctx context.Context) (string, error) {
		deadline, ok := ctx.Deadline()
		if !ok {
			t.Error("probe context has no deadline")
		} else if remaining := time.Until(deadline); remaining <= 0 || remaining > authenticatedTimeout {
			t.Errorf("probe deadline is not bounded: %s", remaining)
		}
		return "authenticated; chats reachable (2 shown)", nil
	})
	if c.Name != authenticatedName || c.Status != statusPass || c.Detail != "authenticated; chats reachable (2 shown)" {
		t.Fatalf("check = %#v", c)
	}

	empty := authenticatedCheck(func(context.Context) (string, error) { return "", nil })
	if empty.Status != statusPass || empty.Detail != "session valid" {
		t.Fatalf("empty detail check = %#v", empty)
	}
}

func TestDoctorOnlineAuthenticatedAuthFailure(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	freshLogin(t, "viewer-1", "cookie-1")
	for _, probeErr := range []error{
		hatch.ErrSessionInvalid,
		fmt.Errorf("wrapped: %w", hatch.ErrNotLoggedIn),
		&hatch.HTTPError{Status: http.StatusUnauthorized, Method: http.MethodPost, Path: "/api/auth/check"},
	} {
		c := authenticatedCheck(func(context.Context) (string, error) { return "", probeErr })
		if c.Status != statusFail || c.Fix != "musechat login" || !strings.Contains(c.Detail, "rejected") {
			t.Errorf("err=%v -> %#v", probeErr, c)
		}
	}
}

func TestDoctorOnlineAuthenticatedOfflineOrTimeout(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	freshLogin(t, "viewer-1", "cookie-1")
	for _, probeErr := range []error{
		context.DeadlineExceeded,
		&hatch.TimeoutError{Message: "slow"},
		&net.DNSError{Err: "no such host", Name: "muse.ai"},
	} {
		c := authenticatedCheck(func(context.Context) (string, error) { return "", probeErr })
		if c.Status != statusWarn || !strings.Contains(c.Detail, "offline or timed out") || c.Fix == "" {
			t.Errorf("err=%v -> %#v", probeErr, c)
		}
	}
}

func TestDoctorOnlineAuthenticatedHidesProbeErrorSecrets(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	freshLogin(t, "viewer-1", "SECRET-COOKIE-VALUE")
	probeErr := errors.New("https://muse.ai/?auth_token=SECRET-TOKEN-VALUE cookie SECRET-COOKIE-VALUE")
	c := authenticatedCheck(func(context.Context) (string, error) { return "", probeErr })
	if c.Status != statusWarn {
		t.Fatalf("check = %#v", c)
	}
	if got := c.Detail + c.Fix; strings.Contains(got, "SECRET") {
		t.Fatalf("check leaked a secret: %#v", c)
	}
}

type doctorRoundTrip func(*http.Request) (*http.Response, error)

func (f doctorRoundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestDoctorOnlineProbeMuseSession(t *testing.T) {
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })

	st := state.Empty()
	st.Cookies["hatch_sess"] = "SECRET-COOKIE-VALUE"
	st.AccessToken = "SECRET-TOKEN-VALUE"
	var seen *http.Request
	reply := func(status int, body string) doctorRoundTrip {
		return func(req *http.Request) (*http.Response, error) {
			seen = req.Clone(req.Context())
			return &http.Response{
				StatusCode: status,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(body)),
				Request:    req,
			}, nil
		}
	}

	http.DefaultTransport = reply(http.StatusOK, `{"ok":true,"result":{"viewer_id":"v1"}}`)
	if detail, err := probeMuseSession(context.Background(), st); err != nil || detail != "session valid" {
		t.Fatalf("probe = %q, %v", detail, err)
	}
	if seen.Method != http.MethodPost || seen.URL.String() != authenticatedURL {
		t.Fatalf("request = %s %s", seen.Method, seen.URL)
	}
	if seen.Header.Get("Cookie") == "" || seen.Header.Get("Authorization") == "" {
		t.Fatalf("session credentials were not sent to Muse: %v", seen.Header)
	}

	http.DefaultTransport = reply(http.StatusUnauthorized, `{}`)
	if _, err := probeMuseSession(context.Background(), st); !hatch.IsAuth(err) {
		t.Fatalf("401 error = %v", err)
	}
	http.DefaultTransport = reply(http.StatusOK, `{"ok":false}`)
	if _, err := probeMuseSession(context.Background(), st); !hatch.IsAuth(err) {
		t.Fatalf("ok:false error = %v", err)
	}
	http.DefaultTransport = reply(http.StatusBadGateway, `SECRET-BODY`)
	if _, err := probeMuseSession(context.Background(), st); err == nil || hatch.IsAuth(err) || strings.Contains(err.Error(), "SECRET") {
		t.Fatalf("502 error = %v", err)
	}
	http.DefaultTransport = doctorRoundTrip(func(*http.Request) (*http.Response, error) {
		return nil, context.DeadlineExceeded
	})
	if _, err := probeMuseSession(context.Background(), st); !isOfflineOrTimeout(err) {
		t.Fatalf("timeout error = %v", err)
	}
}

func TestConfigCheckReportsMissingFileAsInfo(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing.toml")
	t.Setenv("MUSE_CONFIG", missing)

	got := configCheck()

	if got.Status != statusInfo || got.Detail != "not found; using defaults ("+missing+")" {
		t.Fatalf("check = %#v", got)
	}
}

func TestConfigCheckReportsLoadedProxyAndTimeout(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	t.Setenv("MUSE_CONFIG", path)
	body := "proxy = \"http://127.0.0.1:8080\"\nrequest_timeout = \"45s\"\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	got := configCheck()

	if got.Status != statusPass {
		t.Fatalf("check = %#v", got)
	}
	want := "loaded " + path + "; proxy http://127.0.0.1:8080; timeout 45s"
	if got.Detail != want {
		t.Fatalf("detail = %q, want %q", got.Detail, want)
	}
}

func TestConfigCheckReportsUnreadablePathAsFailure(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("MUSE_CONFIG", dir)

	got := configCheck()

	if got.Status != statusFail || !strings.Contains(got.Detail, "cannot read") {
		t.Fatalf("check = %#v", got)
	}
	if got.Fix != "fix or remove "+dir {
		t.Fatalf("fix = %q", got.Fix)
	}
}

func TestSessionCheckDistinguishesCorruptAndSavedSession(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	if err := os.WriteFile(state.Path(), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}

	corrupt := sessionCheck()
	if corrupt.Status != statusFail || !strings.Contains(corrupt.Detail, "corrupt") || !strings.Contains(corrupt.Fix, "delete") {
		t.Fatalf("corrupt check = %#v", corrupt)
	}

	freshLogin(t, "viewer-1", "cookie-1")
	saved := sessionCheck()
	if saved.Status != statusPass || saved.Detail != "session saved" {
		t.Fatalf("saved check = %#v", saved)
	}
}

func TestAccountsCheckReportsCountAndCorruption(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())

	empty := accountsCheck()
	if empty.Status != statusInfo || empty.Detail != "0 saved" {
		t.Fatalf("empty check = %#v", empty)
	}

	if err := os.WriteFile(filepath.Join(state.Dir(), "accounts.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	corrupt := accountsCheck()
	if corrupt.Status != statusWarn || !strings.Contains(corrupt.Detail, "accounts index is corrupt") {
		t.Fatalf("corrupt check = %#v", corrupt)
	}
	if corrupt.Fix != "musechat account list" {
		t.Fatalf("fix = %q", corrupt.Fix)
	}
}

func TestStateChecksIncludeStateFilePermissionsWhenSaved(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	freshLogin(t, "viewer-1", "cookie-1")

	checks := stateChecks(runtime.GOOS)

	session := findCheck(t, checks, "session")
	if session.Status != statusPass {
		t.Fatalf("session check = %#v", session)
	}
	stateFile := findCheck(t, checks, "state file")
	if stateFile.Status != statusPass {
		t.Fatalf("state file check = %#v", stateFile)
	}
	accountsCheck := findCheck(t, checks, "accounts")
	if accountsCheck.Status != statusInfo {
		t.Fatalf("accounts check = %#v", accountsCheck)
	}
}
