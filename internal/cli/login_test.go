package cli

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Furtsy/musechat/internal/hatch"

	"github.com/Furtsy/musechat/internal/accounts"
	"github.com/Furtsy/musechat/internal/state"
)

func captureStdout(t *testing.T, run func()) string {
	t.Helper()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	original := os.Stdout
	os.Stdout = writer
	run()
	os.Stdout = original
	_ = writer.Close()
	data, _ := io.ReadAll(reader)
	return string(data)
}

func freshLogin(t *testing.T, viewer, cookie string) state.State {
	t.Helper()
	st := state.Empty()
	st.ViewerID = viewer
	st.Cookies["hatch_sess"] = cookie
	if err := state.Save(&st); err != nil {
		t.Fatal(err)
	}
	return st
}

func TestContactComesFromRestNotCommandName(t *testing.T) {
	none := flags{values: map[string]string{}, bools: map[string]bool{}}
	if got := contactFromFlags(none, nil); got != "" {
		t.Fatalf("bare `login` gave contact %q", got)
	}
	if got := contactFromFlags(none, []string{"me@example.com"}); got != "me@example.com" {
		t.Fatalf("contact = %q", got)
	}
	withEmail := flags{values: map[string]string{"email": "flag@example.com"}, bools: map[string]bool{}}
	if got := contactFromFlags(withEmail, []string{"other"}); got != "flag@example.com" {
		t.Fatalf("--email must win, got %q", got)
	}
}

func TestAnnounceLoginRefreshesSavedAccount(t *testing.T) {
	t.Setenv("MUSE_STATE_DIR", t.TempDir())
	textFlags := flags{values: map[string]string{"label": "50%"}, bools: map[string]bool{}}

	out := captureStdout(t, func() { announceLogin(textFlags, freshLogin(t, "v1", "c1"), "Logged in.\n") })
	if !strings.Contains(out, "Account saved: 50%") || strings.Contains(out, "Already saved") {
		t.Fatalf("first login output = %q", out)
	}

	out = captureStdout(t, func() {
		announceLogin(flags{values: map[string]string{}, bools: map[string]bool{}}, freshLogin(t, "v1", "c2"), "Logged in.\n")
	})
	if !strings.Contains(out, "Already saved, session refreshed: 50%") {
		t.Fatalf("second login output = %q", out)
	}
	if list, err := accounts.List(); err != nil || len(list) != 1 {
		t.Fatalf("list = %#v err = %v", list, err)
	}

	jsonFlags := flags{values: map[string]string{}, bools: map[string]bool{"json": true}}
	out = captureStdout(t, func() { announceLogin(jsonFlags, freshLogin(t, "v1", "c3"), "") })
	var result map[string]any
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		t.Fatalf("json output %q: %v", out, err)
	}
	if result["already_saved"] != true || result["viewer_id"] != "v1" {
		t.Fatalf("json result = %#v", result)
	}
}

func TestLoginWithoutTerminalExplainsFlags(t *testing.T) {
	if isTTY(os.Stdin) {
		t.Skip("stdin is a terminal")
	}
	err := loginCommand(&state.State{}, flags{}, nil, painter{}, func(string, string) {})
	if err == nil || !strings.Contains(err.Error(), "needs a terminal") || !strings.Contains(err.Error(), "--cookie-stdin") {
		t.Fatalf("err = %v", err)
	}
}

func TestApplyBootstrapCopiesSessionFields(t *testing.T) {
	st := &state.State{Cookies: map[string]string{"old": "1"}}

	applyBootstrap(st, hatch.BootstrapInfo{
		VMID:        "vm-1",
		GatewayURL:  "wss://gateway.example",
		AuthToken:   "auth-token",
		NotaryToken: "notary-token",
	})

	if st.VMID != "vm-1" || st.GatewayURL != "wss://gateway.example" ||
		st.AuthToken != "auth-token" || st.NotaryToken != "notary-token" {
		t.Fatalf("applyBootstrap did not copy bootstrap fields: %+v", st)
	}
	if st.Cookies["old"] != "1" {
		t.Fatalf("nil bootstrap cookies replaced existing cookies: %v", st.Cookies)
	}

	withCookies := &state.State{Cookies: map[string]string{"old": "1"}}
	applyBootstrap(withCookies, hatch.BootstrapInfo{Cookies: map[string]string{"hatch_sess": "fresh"}})
	if withCookies.Cookies["hatch_sess"] != "fresh" || withCookies.Cookies["old"] != "" {
		t.Fatalf("non-nil bootstrap cookies were not adopted: %v", withCookies.Cookies)
	}
}

func TestLoginWithCookieInputRejectsUnusableCookiesWithoutDialing(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  string
	}{
		{name: "header without session cookie", input: "foo=bar", want: "hatch_sess"},
		{name: "empty input", input: "   ", want: "hatch_sess"},
		{name: "broken json", input: "{not-json", want: "parsed"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := &state.State{Cookies: map[string]string{}}
			f := flags{values: map[string]string{}, bools: map[string]bool{}}

			err := loginWithCookieInput(st, tc.input, f, makePainter(false), func(string, string) {})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("loginWithCookieInput error = %v, want containing %q", err, tc.want)
			}
		})
	}
}

func TestLoginCommandRejectsCookieMissingSession(t *testing.T) {
	st := &state.State{Cookies: map[string]string{}}
	f := flags{values: map[string]string{"cookie": "foo=bar"}, bools: map[string]bool{}}

	err := loginCommand(st, f, nil, makePainter(false), func(string, string) {})
	if err == nil || !strings.Contains(err.Error(), "hatch_sess") {
		t.Fatalf("loginCommand error = %v, want missing hatch_sess", err)
	}
}

func TestLoginCommandRejectsMissingCookiesFile(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing-cookies.txt")
	st := &state.State{Cookies: map[string]string{}}
	f := flags{values: map[string]string{"cookies-file": missing}, bools: map[string]bool{}}

	err := loginCommand(st, f, nil, makePainter(false), func(string, string) {})
	if err == nil || !strings.Contains(err.Error(), "cannot read cookies file") {
		t.Fatalf("loginCommand error = %v, want cookies file read failure", err)
	}
}

func TestBootstrapCookieSessionRejectsInvalidProxy(t *testing.T) {
	st := &state.State{Cookies: map[string]string{}}
	_, err := bootstrapCookieSession(st, map[string]string{"hatch_sess": "cookie-1"}, "socks5://127.0.0.1:1080", func(string, string) {})
	if err == nil || !strings.Contains(err.Error(), "proxy") {
		t.Fatalf("bootstrapCookieSession error = %v, want invalid proxy error", err)
	}
}

func TestChooseSignInMethodHiddenCookieInput(t *testing.T) {
	withStdin(t, "")
	oldReader := stdinReader
	stdinReader = newLineReader("3\nfoo=bar\n")
	t.Cleanup(func() { stdinReader = oldReader })

	var handled bool
	var err error
	captureStderr(t, func() {
		handled, err = chooseSignInMethod(
			&state.State{Cookies: map[string]string{}},
			flags{values: map[string]string{}, bools: map[string]bool{}},
			makePainter(false),
			func(string, string) {},
		)
	})

	if !handled {
		t.Fatal("chooseSignInMethod should handle the hidden cookie path")
	}
	if err == nil || !strings.Contains(err.Error(), "hatch_sess") {
		t.Fatalf("chooseSignInMethod error = %v, want missing hatch_sess", err)
	}
}
