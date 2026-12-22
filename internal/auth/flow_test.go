package auth

import (
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/Furtsy/musechat/internal/httpx"
)

type fakeReply struct {
	status  int
	body    string
	cookies []*http.Cookie
	err     error
}

type seenRequest struct {
	method string
	path   string
	header http.Header
	body   string
}

// fakeMuse replaces http.DefaultTransport so no test touches the network.
type fakeMuse struct {
	mu      sync.Mutex
	replies map[string]fakeReply
	seen    []seenRequest
}

func (f *fakeMuse) RoundTrip(req *http.Request) (*http.Response, error) {
	var body string
	if req.Body != nil {
		raw, _ := io.ReadAll(req.Body)
		body = string(raw)
	}
	f.mu.Lock()
	f.seen = append(f.seen, seenRequest{req.Method, req.URL.Path, req.Header.Clone(), body})
	reply, ok := f.replies[req.URL.Path]
	f.mu.Unlock()
	if !ok {
		reply = fakeReply{status: http.StatusNotFound}
	}
	if reply.err != nil {
		return nil, reply.err
	}
	header := http.Header{"Content-Type": []string{"application/json"}}
	for _, c := range reply.cookies {
		header.Add("Set-Cookie", c.String())
	}
	return &http.Response{
		StatusCode: reply.status,
		Header:     header,
		Body:       io.NopCloser(strings.NewReader(reply.body)),
		Request:    req,
	}, nil
}

func (f *fakeMuse) paths() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, 0, len(f.seen))
	for _, s := range f.seen {
		out = append(out, s.path)
	}
	return out
}

func (f *fakeMuse) last(path string) (seenRequest, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range slices.Backward(f.seen) {
		if r.path == path {
			return r, true
		}
	}
	return seenRequest{}, false
}

func installFake(t *testing.T, replies map[string]fakeReply) (*fakeMuse, *httpx.Client) {
	t.Helper()
	fake := &fakeMuse{replies: replies}
	old := http.DefaultTransport
	http.DefaultTransport = fake
	t.Cleanup(func() { http.DefaultTransport = old })
	return fake, httpx.New(nil, "")
}

func happyReplies() map[string]fakeReply {
	return map[string]fakeReply{
		"/":                            {status: 200, body: "<html></html>", cookies: []*http.Cookie{{Name: "hatch_sess", Value: "primed"}}},
		"/api/auth/native/restart":     {status: 200, body: `{"result":{"csrf_token":"tok"}}`},
		"/api/auth/native/send-otp":    {status: 200, body: `{"ok":true}`},
		"/api/auth/native/confirm-otp": {status: 200, body: `{"ok":true}`},
		"/api/auth/save-account":       {status: 200, body: `{}`},
		"/api/auth/check":              {status: 200, body: `{"ok":true,"result":{"access_token":"at","viewer_id":"v1"}}`},
	}
}

func okCode(code string) func() (string, error) {
	return func() (string, error) { return code, nil }
}

func TestRestartFlowReturnsCSRFFromTopLevelCamelCase(t *testing.T) {
	r := happyReplies()
	r["/api/auth/native/restart"] = fakeReply{status: 200, body: `{"csrfToken":"abc"}`}
	_, client := installFake(t, r)
	csrf, waterfall, err := RestartFlow(client)
	if err != nil || csrf != "abc" || waterfall == "" {
		t.Fatalf("got %q %q %v", csrf, waterfall, err)
	}
}

func TestRestartFlowFailsWithoutCSRF(t *testing.T) {
	r := happyReplies()
	r["/api/auth/native/restart"] = fakeReply{status: 200, body: `{}`}
	_, client := installFake(t, r)
	if _, _, err := RestartFlow(client); err == nil || !strings.Contains(err.Error(), "no CSRF token") {
		t.Fatalf("err = %v", err)
	}
}

func TestRestartFlowReportsHTTPFailure(t *testing.T) {
	r := happyReplies()
	r["/api/auth/native/restart"] = fakeReply{status: 500, body: `{"error":"boom for a@b.co"}`}
	_, client := installFake(t, r)
	_, _, err := RestartFlow(client)
	if err == nil || !strings.Contains(err.Error(), "cannot start the login flow: boom for [email]") {
		t.Fatalf("err = %v", err)
	}
}

func TestRestartFlowPropagatesTransportError(t *testing.T) {
	r := happyReplies()
	r["/api/auth/native/restart"] = fakeReply{err: errors.New("dial down")}
	_, client := installFake(t, r)
	if _, _, err := RestartFlow(client); err == nil || !strings.Contains(err.Error(), "dial down") {
		t.Fatalf("err = %v", err)
	}
}

func TestSendOTPSendsContactAndChallengeHeaders(t *testing.T) {
	fake, client := installFake(t, happyReplies())
	if _, err := SendOTP(client, "me@x.io", "US", "csrf1", "wf1"); err != nil {
		t.Fatal(err)
	}
	req, ok := fake.last("/api/auth/native/send-otp")
	if !ok {
		t.Fatal("send-otp not called")
	}
	if got := req.header.Get("x-hatch-csrf-token"); got != "csrf1" {
		t.Fatalf("csrf header = %q", got)
	}
	if got := req.header.Get("x-hatch-caa-reg-entry-point"); got != "login_home" {
		t.Fatalf("entry point = %q", got)
	}
	if !strings.Contains(req.body, `"contact_point":"me@x.io"`) || !strings.Contains(req.body, `"region":"US"`) {
		t.Fatalf("body = %s", req.body)
	}
}

func TestSendOTPFailsOnRejection(t *testing.T) {
	r := happyReplies()
	r["/api/auth/native/send-otp"] = fakeReply{status: 429, body: `{"message":"slow down"}`}
	_, client := installFake(t, r)
	if _, err := SendOTP(client, "me@x.io", "US", "c", "w"); err == nil || !strings.Contains(err.Error(), "cannot send the one-time code: slow down") {
		t.Fatalf("err = %v", err)
	}
}

func TestSendOTPPropagatesTransportError(t *testing.T) {
	r := happyReplies()
	r["/api/auth/native/send-otp"] = fakeReply{err: errors.New("reset")}
	_, client := installFake(t, r)
	if _, err := SendOTP(client, "me@x.io", "US", "c", "w"); err == nil {
		t.Fatal("want error")
	}
}

func TestConfirmOTPTrimsCode(t *testing.T) {
	fake, client := installFake(t, happyReplies())
	if _, err := ConfirmOTP(client, "  123456\n", "c", "w"); err != nil {
		t.Fatal(err)
	}
	req, _ := fake.last("/api/auth/native/confirm-otp")
	if !strings.Contains(req.body, `"otp_code":"123456"`) {
		t.Fatalf("body = %s", req.body)
	}
}

func TestConfirmOTPRejectedCode(t *testing.T) {
	r := happyReplies()
	r["/api/auth/native/confirm-otp"] = fakeReply{status: 400, body: `{"error":"bad code"}`}
	_, client := installFake(t, r)
	if _, err := ConfirmOTP(client, "1", "c", "w"); err == nil || !strings.Contains(err.Error(), "The code was rejected: bad code") {
		t.Fatalf("err = %v", err)
	}
}

func TestConfirmOTPPropagatesTransportError(t *testing.T) {
	r := happyReplies()
	r["/api/auth/native/confirm-otp"] = fakeReply{err: errors.New("reset")}
	_, client := installFake(t, r)
	if _, err := ConfirmOTP(client, "1", "c", "w"); err == nil {
		t.Fatal("want error")
	}
}

func TestFinishLoginReturnsTokenAndViewer(t *testing.T) {
	fake, client := installFake(t, happyReplies())
	token, viewer, err := FinishLogin(client, "c", "w")
	if err != nil || token != "at" || viewer != "v1" {
		t.Fatalf("got %q %q %v", token, viewer, err)
	}
	check, _ := fake.last("/api/auth/check")
	if check.header.Get("x-hatch-csrf-token") != "" {
		t.Fatal("check must not carry OTP challenge headers")
	}
	if got := check.header.Get("referer"); got != "https://muse.ai/thread/new" {
		t.Fatalf("referer = %q", got)
	}
}

func TestFinishLoginToleratesSaveAccountFailure(t *testing.T) {
	r := happyReplies()
	r["/api/auth/save-account"] = fakeReply{err: errors.New("nope")}
	_, client := installFake(t, r)
	if _, _, err := FinishLogin(client, "c", "w"); err != nil {
		t.Fatalf("err = %v", err)
	}
}

func TestFinishLoginFailsWhenCheckReportsNotOK(t *testing.T) {
	r := happyReplies()
	r["/api/auth/check"] = fakeReply{status: 200, body: `{"ok":false,"error":"nope"}`}
	_, client := installFake(t, r)
	if _, _, err := FinishLogin(client, "c", "w"); err == nil || !strings.Contains(err.Error(), "Login did not complete: nope") {
		t.Fatalf("err = %v", err)
	}
}

func TestFinishLoginFailsOnHTTPError(t *testing.T) {
	r := happyReplies()
	r["/api/auth/check"] = fakeReply{status: 401, body: ``}
	_, client := installFake(t, r)
	if _, _, err := FinishLogin(client, "c", "w"); err == nil || !strings.Contains(err.Error(), "HTTP 401") {
		t.Fatalf("err = %v", err)
	}
}

func TestFinishLoginFailsWithoutAccessToken(t *testing.T) {
	r := happyReplies()
	r["/api/auth/check"] = fakeReply{status: 200, body: `{"ok":true}`}
	_, client := installFake(t, r)
	if _, _, err := FinishLogin(client, "c", "w"); err == nil || !strings.Contains(err.Error(), "no access token") {
		t.Fatalf("err = %v", err)
	}
}

func TestFinishLoginPropagatesCheckTransportError(t *testing.T) {
	r := happyReplies()
	r["/api/auth/check"] = fakeReply{err: errors.New("reset")}
	_, client := installFake(t, r)
	if _, _, err := FinishLogin(client, "c", "w"); err == nil {
		t.Fatal("want error")
	}
}

func TestPrimeSessionStoresSessionCookie(t *testing.T) {
	_, client := installFake(t, happyReplies())
	PrimeSession(client)
	if client.Cookies["hatch_sess"] != "primed" {
		t.Fatalf("cookies = %v", client.Cookies)
	}
}

func TestPrimeSessionIgnoresTransportError(t *testing.T) {
	_, client := installFake(t, map[string]fakeReply{"/": {err: errors.New("down")}})
	PrimeSession(client)
	if len(client.Cookies) != 0 {
		t.Fatalf("cookies = %v", client.Cookies)
	}
}

func TestFetchViewerID(t *testing.T) {
	_, client := installFake(t, happyReplies())
	if got := FetchViewerID(client); got != "v1" {
		t.Fatalf("got %q", got)
	}
}

func TestFetchViewerIDEmptyOnHTTPFailure(t *testing.T) {
	_, client := installFake(t, map[string]fakeReply{"/api/auth/check": {status: 403}})
	if got := FetchViewerID(client); got != "" {
		t.Fatalf("got %q", got)
	}
}

func TestFetchViewerIDEmptyOnTransportError(t *testing.T) {
	_, client := installFake(t, map[string]fakeReply{"/api/auth/check": {err: errors.New("down")}})
	if got := FetchViewerID(client); got != "" {
		t.Fatalf("got %q", got)
	}
}

func TestNativeLoginHappyPath(t *testing.T) {
	fake, client := installFake(t, happyReplies())
	var logs []string
	token, viewer, err := NativeLogin(client, " me@x.io ", " us ", okCode("424242"), func(s string) { logs = append(logs, s) })
	if err != nil || token != "at" || viewer != "v1" {
		t.Fatalf("got %q %q %v", token, viewer, err)
	}
	want := []string{"/", "/api/auth/native/restart", "/api/auth/native/send-otp", "/api/auth/native/confirm-otp", "/api/auth/save-account", "/api/auth/check"}
	if got := strings.Join(fake.paths(), ","); got != strings.Join(want, ",") {
		t.Fatalf("call order = %s", got)
	}
	if len(logs) != 3 || strings.Contains(strings.Join(logs, " "), "me@x.io") {
		t.Fatalf("logs = %v", logs)
	}
	send, _ := fake.last("/api/auth/native/send-otp")
	if !strings.Contains(send.body, `"region":"US"`) || !strings.Contains(send.body, `"contact_point":"me@x.io"`) {
		t.Fatalf("send body = %s", send.body)
	}
}

func TestNativeLoginValidatesInputsBeforeNetwork(t *testing.T) {
	cases := map[string][2]string{
		"empty contact":  {"  ", "US"},
		"short region":   {"a@b.co", "U"},
		"long region":    {"a@b.co", "USA"},
		"digit region":   {"a@b.co", "U1"},
		"symbol region":  {"a@b.co", "!!"},
		"low-byte range": {"a@b.co", "U\x00"},
	}
	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			fake, client := installFake(t, happyReplies())
			if _, _, err := NativeLogin(client, in[0], in[1], okCode("1"), nil); err == nil {
				t.Fatal("want error")
			}
			if len(fake.paths()) != 0 {
				t.Fatalf("network used: %v", fake.paths())
			}
		})
	}
}

func TestNativeLoginStopsWhenRestartFails(t *testing.T) {
	r := happyReplies()
	r["/api/auth/native/restart"] = fakeReply{status: 500}
	fake, client := installFake(t, r)
	if _, _, err := NativeLogin(client, "a@b.co", "US", okCode("1"), nil); err == nil {
		t.Fatal("want error")
	}
	if _, called := fake.last("/api/auth/native/send-otp"); called {
		t.Fatal("send-otp must not run")
	}
}

func TestNativeLoginStopsWhenSendOTPFails(t *testing.T) {
	r := happyReplies()
	r["/api/auth/native/send-otp"] = fakeReply{status: 500}
	_, client := installFake(t, r)
	asked := false
	_, _, err := NativeLogin(client, "a@b.co", "US", func() (string, error) { asked = true; return "1", nil }, nil)
	if err == nil || asked {
		t.Fatalf("err = %v asked = %v", err, asked)
	}
}

func TestNativeLoginSurfacesRedactedSendOTPBodyError(t *testing.T) {
	r := happyReplies()
	r["/api/auth/native/send-otp"] = fakeReply{status: 200, body: `{"error":"unknown a@b.co"}`}
	_, client := installFake(t, r)
	_, _, err := NativeLogin(client, "a@b.co", "US", okCode("1"), nil)
	if err == nil || !strings.Contains(err.Error(), "cannot send the code: unknown [email]") {
		t.Fatalf("err = %v", err)
	}
}

func TestNativeLoginPropagatesCodePromptError(t *testing.T) {
	_, client := installFake(t, happyReplies())
	want := errors.New("cancelled by user")
	_, _, err := NativeLogin(client, "a@b.co", "US", func() (string, error) { return "", want }, nil)
	if !errors.Is(err, want) {
		t.Fatalf("err = %v", err)
	}
}

func TestNativeLoginRejectsBlankCode(t *testing.T) {
	fake, client := installFake(t, happyReplies())
	_, _, err := NativeLogin(client, "a@b.co", "US", okCode("   "), nil)
	if err == nil || !strings.Contains(err.Error(), "no code entered") {
		t.Fatalf("err = %v", err)
	}
	if _, called := fake.last("/api/auth/native/confirm-otp"); called {
		t.Fatal("confirm must not run")
	}
}

func TestNativeLoginStopsWhenCodeRejected(t *testing.T) {
	r := happyReplies()
	r["/api/auth/native/confirm-otp"] = fakeReply{status: 400, body: `{"error":"wrong"}`}
	fake, client := installFake(t, r)
	if _, _, err := NativeLogin(client, "a@b.co", "US", okCode("1"), nil); err == nil {
		t.Fatal("want error")
	}
	if _, called := fake.last("/api/auth/check"); called {
		t.Fatal("check must not run")
	}
}

func TestParseCookieInputEmptyReturnsEmptyMap(t *testing.T) {
	got, err := ParseCookieInput("   ")
	if err != nil || got == nil || len(got) != 0 {
		t.Fatalf("got %v %v", got, err)
	}
}

func TestParseCookieInputRejectsMalformedJSON(t *testing.T) {
	if _, err := ParseCookieInput(`{"a":`); err == nil || !strings.Contains(err.Error(), "cannot be parsed") {
		t.Fatalf("err = %v", err)
	}
}

func TestParseCookieInputJSONObjectWithCookiesMap(t *testing.T) {
	got, err := ParseCookieInput(`{"cookies":{"a":"1","b":{"value":"2"},"c":"","d":5}}`)
	if err != nil || got["a"] != "1" || got["b"] != "2" || len(got) != 2 {
		t.Fatalf("got %v %v", got, err)
	}
}

func TestParseCookieInputJSONArrayUnsupportedElementsIgnored(t *testing.T) {
	got, err := ParseCookieInput(`[1,{"name":"","value":"x"},{"name":"k","value":{"value":"v"}},{"name":"o","value":"z","domain":"evil.com"}]`)
	if err != nil || len(got) != 1 || got["k"] != "v" {
		t.Fatalf("got %v %v", got, err)
	}
}

func TestParseCookieInputJSONScalarInsideArrayBracketIsParsedAsEmpty(t *testing.T) {
	got, err := ParseCookieInput(`[]`)
	if err != nil || len(got) != 0 {
		t.Fatalf("got %v %v", got, err)
	}
}

func TestParseNetscapeSkipsForeignAndShortLines(t *testing.T) {
	text := "# Netscape\r\n" +
		"evil.com\tTRUE\t/\tTRUE\t0\tx\ty\r\n" +
		".muse.ai\tTRUE\t/\tTRUE\t0\tshort\r\n" +
		".muse.ai\tTRUE\t/\tTRUE\t0\thatch_sess\tabc\r\n" +
		"muse.ai\tTRUE\t/\tTRUE\t0\tempty\t \r\n" +
		"\r\n"
	got, err := ParseCookieInput(text)
	if err != nil || len(got) != 1 || got["hatch_sess"] != "abc" {
		t.Fatalf("got %v %v", got, err)
	}
}

func TestParseCookieInputTabbedFileWithNoMuseCookiesYieldsEmptyMap(t *testing.T) {
	got, err := ParseCookieInput("evil.com\tTRUE\t/\tTRUE\t0\tx\ty")
	if err != nil || len(got) != 0 {
		t.Fatalf("got %v %v", got, err)
	}
}

func TestParseCookieInputHeaderIgnoresBlankPairs(t *testing.T) {
	got, err := ParseCookieInput("a=1; =x; b=; c=3;nonsense")
	if err != nil || len(got) != 2 || got["a"] != "1" || got["c"] != "3" {
		t.Fatalf("got %v %v", got, err)
	}
}

func TestParseCookieInputShortBareTokenRejected(t *testing.T) {
	if _, err := ParseCookieInput("short"); err == nil {
		t.Fatal("want error")
	}
}

func TestStrRendersNonStringValues(t *testing.T) {
	if str(nil) != "" || str(float64(7)) != "7" || str(true) != "true" {
		t.Fatal("unexpected str output")
	}
}

func TestMaskContactShortAndBlankValues(t *testing.T) {
	if got := MaskContact("1234"); got != "***" {
		t.Fatalf("got %q", got)
	}
	if got := MaskContact("   "); got != "" {
		t.Fatalf("got %q", got)
	}
}

func TestNativeLoginReportsTwoFactorInsteadOfAFailedCheck(t *testing.T) {
	for name, body := range map[string]string{
		"top level": `{"registration_state":"two_factor_required","two_factor_required":true,"two_factor_methods":[{"method_type":"SMS"}]}`,
		"in result": `{"ok":true,"result":{"two_factor_required":true}}`,
	} {
		t.Run(name, func(t *testing.T) {
			r := happyReplies()
			r["/api/auth/native/confirm-otp"] = fakeReply{status: 200, body: body}
			fake, client := installFake(t, r)
			_, _, err := NativeLogin(client, "me@x.io", "US", okCode("1"), nil)
			if !errors.Is(err, ErrTwoFactor) {
				t.Fatalf("err = %v, want ErrTwoFactor", err)
			}
			if _, called := fake.last("/api/auth/check"); called {
				t.Fatal("must not call /api/auth/check once two-factor is required")
			}
		})
	}
}
