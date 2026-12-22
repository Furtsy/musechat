// Package auth implements muse.ai's native one-time-code login flow and the
// cookie-import formats users already have. It intentionally avoids Playwright
// and browser automation.
package auth

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/Furtsy/musechat/internal/httpx"
	"github.com/Furtsy/musechat/internal/id"
	"github.com/Furtsy/musechat/internal/textutil"
)

const (
	base = "https://muse.ai"

	maxErrorDetailRunes = 200
	minBareTokenLen     = 16
)

var (
	emailPattern     = regexp.MustCompile(`[^\s@:]+@[^\s@:]+`)
	phonePattern     = regexp.MustCompile(`\+?\d[\d()\s-]{6,}\d`)
	spacePattern     = regexp.MustCompile(`\s+`)
	contactPattern   = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)
	bareTokenPattern = regexp.MustCompile(`^[A-Za-z0-9._~%+-]+$`)
)

func asMap(value any) map[string]any {
	m, _ := value.(map[string]any)
	return m
}

func str(value any) string {
	if value == nil {
		return ""
	}
	if text, ok := value.(string); ok {
		return text
	}
	return fmt.Sprint(value)
}

func pick(fields map[string]any, keys ...string) string {
	for _, key := range keys {
		if value := str(fields[key]); value != "" {
			return value
		}
	}
	return ""
}

// pickResult looks for the first non-empty key at the top level of fields, then
// under fields["result"].
func pickResult(fields map[string]any, keys ...string) string {
	if value := pick(fields, keys...); value != "" {
		return value
	}
	return pick(asMap(fields["result"]), keys...)
}

func redact(text string) string {
	text = emailPattern.ReplaceAllString(text, "[email]")
	text = phonePattern.ReplaceAllString(text, "[number]")
	text = spacePattern.ReplaceAllString(text, " ")
	return strings.TrimSpace(text)
}

// errorFrom redacts before truncating so a cut can never split an email or
// phone number into something the patterns no longer recognise.
func errorFrom(resp *httpx.Response, fallback string) error {
	detail := pick(asMap(resp.Data), "error", "message", "detail")
	if detail == "" {
		detail = resp.Text
	}
	detail = textutil.TruncateRunes(redact(detail), maxErrorDetailRunes)
	if detail == "" {
		detail = fmt.Sprintf("HTTP %d", resp.Status)
	}
	return fmt.Errorf("%s: %s", fallback, detail)
}

// MaskContact hides most of an email address or phone number.
func MaskContact(contact string) string {
	value := strings.TrimSpace(contact)
	if value == "" {
		return ""
	}
	if LooksLikeEmail(value) {
		parts := strings.SplitN(value, "@", 2)
		head := "*"
		if local := []rune(parts[0]); len(local) > 0 {
			head = string(local[:1])
		}
		return head + "***@" + parts[1]
	}
	runes := []rune(value)
	if len(runes) <= 4 {
		return "***"
	}
	return "***" + string(runes[len(runes)-2:])
}

func LooksLikeEmail(contact string) bool {
	return contactPattern.MatchString(strings.TrimSpace(contact))
}

// RestartFlow starts the native login flow and returns its CSRF token.
func RestartFlow(client *httpx.Client) (csrf, waterfallID string, err error) {
	waterfallID = id.New()
	resp, err := client.JSON("POST", base+"/api/auth/native/restart", map[string]any{}, httpx.AuthHeaders(waterfallID), 0)
	if err != nil {
		return "", "", err
	}
	if !resp.OK {
		return "", "", errorFrom(resp, "cannot start the login flow")
	}
	csrf = pickResult(asMap(resp.Data), "csrf_token", "csrfToken")
	if csrf == "" {
		return "", "", errors.New("login flow started but no CSRF token was returned")
	}
	return csrf, waterfallID, nil
}

// ErrTwoFactor means the account has two-factor authentication turned on, which
// the native code login cannot complete.
var ErrTwoFactor = errors.New("this account uses two-factor authentication, which musechat cannot complete; run `musechat login --browser` instead")

func requiresTwoFactor(confirmed map[string]any) bool {
	for _, fields := range []map[string]any{confirmed, asMap(confirmed["result"])} {
		if required, _ := fields["two_factor_required"].(bool); required {
			return true
		}
		if str(fields["registration_state"]) == "two_factor_required" {
			return true
		}
	}
	return false
}

func otpHeaders(csrf, waterfallID string) map[string]string {
	headers := httpx.AuthHeaders(waterfallID)
	headers["x-hatch-csrf-token"] = csrf
	headers["x-hatch-caa-reg-entry-point"] = "login_home"
	return headers
}

func SendOTP(client *httpx.Client, contact, region, csrf, waterfallID string) (map[string]any, error) {
	resp, err := client.JSON("POST", base+"/api/auth/native/send-otp",
		map[string]any{"contact_point": contact, "region": region}, otpHeaders(csrf, waterfallID), 0)
	if err != nil {
		return nil, err
	}
	if !resp.OK {
		return nil, errorFrom(resp, "cannot send the one-time code")
	}
	return asMap(resp.Data), nil
}

func ConfirmOTP(client *httpx.Client, code, csrf, waterfallID string) (map[string]any, error) {
	resp, err := client.JSON("POST", base+"/api/auth/native/confirm-otp",
		map[string]any{"otp_code": strings.TrimSpace(code)}, otpHeaders(csrf, waterfallID), 0)
	if err != nil {
		return nil, err
	}
	if !resp.OK {
		return nil, errorFrom(resp, "The code was rejected")
	}
	return asMap(resp.Data), nil
}

// FinishLogin completes the flow and returns the access token and viewer id.
func FinishLogin(client *httpx.Client, csrf, waterfallID string) (accessToken, viewerID string, err error) {
	// save-account and check are session-level calls, not part of the OTP
	// challenge. The reference native client does not send the OTP CSRF or
	// waterfall headers here; sending stale challenge headers makes Muse treat
	// the admission as invalid.
	_ = csrf
	_ = waterfallID

	// Best-effort: some accounts skip account saving.
	_, _ = client.JSON("POST", base+"/api/auth/save-account", nil, httpx.APIHeaders(), 0)

	checkHeaders := httpx.APIHeaders()
	checkHeaders["referer"] = base + "/thread/new"
	check, err := client.JSON("POST", base+"/api/auth/check", nil, checkHeaders, 0)
	if err != nil {
		return "", "", err
	}
	body := asMap(check.Data)
	if !check.OK || body["ok"] == false {
		return "", "", errorFrom(check, "Login did not complete")
	}
	accessToken = pickResult(body, "access_token")
	viewerID = pickResult(body, "viewer_id")
	if accessToken == "" {
		return "", "", errors.New("login completed but no access token was returned")
	}
	return accessToken, viewerID, nil
}

// PrimeSession performs the initial browser-like homepage navigation. Muse
// sets session cookies during this step; some accounts reject a native login
// that starts at /api/auth/native/restart without it.
func PrimeSession(client *httpx.Client) {
	_, _ = client.Do("GET", base+"/", nil, map[string]string{
		"accept":         "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
		"sec-fetch-site": "none",
		"sec-fetch-mode": "navigate",
		"sec-fetch-dest": "document",
	}, 0)
}

// FetchViewerID asks muse.ai for the current viewer id using an existing cookie
// session. It is best-effort and used to label the TUI account row.
func FetchViewerID(client *httpx.Client) string {
	resp, err := client.JSON("POST", base+"/api/auth/check", nil, httpx.APIHeaders(), 0)
	if err != nil || !resp.OK {
		return ""
	}
	return pickResult(asMap(resp.Data), "viewer_id")
}

// NativeLogin runs restart -> send-otp -> onCode -> confirm -> finish.
func NativeLogin(client *httpx.Client, contact, region string, onCode func() (string, error), log func(string)) (string, string, error) {
	contact = strings.TrimSpace(contact)
	if contact == "" {
		return "", "", errors.New("an email address or phone number is required")
	}
	if log == nil {
		log = func(string) {}
	}
	region = strings.ToUpper(strings.TrimSpace(region))
	if len(region) != 2 || region[0] < 'A' || region[0] > 'Z' || region[1] < 'A' || region[1] > 'Z' {
		return "", "", errors.New("region must be a two-letter code, e.g. US or TR")
	}
	log("Starting muse.ai native login...")
	PrimeSession(client)
	csrf, waterfallID, err := RestartFlow(client)
	if err != nil {
		return "", "", err
	}
	log(fmt.Sprintf("Sending a one-time code to %s (region %s)...", MaskContact(contact), region))
	sent, err := SendOTP(client, contact, region, csrf, waterfallID)
	if err != nil {
		return "", "", err
	}
	if message := str(sent["error"]); message != "" {
		return "", "", fmt.Errorf("cannot send the code: %s", redact(message))
	}
	code, err := onCode()
	if err != nil {
		return "", "", err
	}
	if strings.TrimSpace(code) == "" {
		return "", "", errors.New("no code entered")
	}
	confirmed, err := ConfirmOTP(client, code, csrf, waterfallID)
	if err != nil {
		return "", "", err
	}
	if requiresTwoFactor(confirmed) {
		return "", "", ErrTwoFactor
	}
	log("Code accepted, finishing login...")
	return FinishLogin(client, csrf, waterfallID)
}

// cookieValue reads a cookie value that is either a plain string or an object
// with a "value" field.
func cookieValue(raw any) string {
	switch v := raw.(type) {
	case string:
		return v
	case map[string]any:
		return str(v["value"])
	}
	return ""
}

func fromCookieArray(items []any) map[string]string {
	out := map[string]string{}
	for _, item := range items {
		cookie := asMap(item)
		if cookie == nil || !httpx.IsMuseDomain(str(cookie["domain"])) {
			continue
		}
		if name, value := str(cookie["name"]), cookieValue(cookie["value"]); name != "" && value != "" {
			out[name] = value
		}
	}
	return out
}

func fromMap(items map[string]any) map[string]string {
	out := map[string]string{}
	for name, raw := range items {
		if value := cookieValue(raw); name != "" && value != "" {
			out[name] = value
		}
	}
	return out
}

// ParseCookieInput accepts a cookie header, a bare hatch_sess value, a
// Netscape cookies.txt, a Playwright storage-state JSON, or a plain JSON map.
func ParseCookieInput(input string) (map[string]string, error) {
	text := strings.TrimSpace(input)
	if text == "" {
		return map[string]string{}, nil
	}
	if text[0] == '{' || text[0] == '[' {
		return parseJSONCookies(text)
	}
	if cookies, ok := parseNetscapeCookies(text); ok {
		return cookies, nil
	}
	if cookies := parseHeaderCookies(text); len(cookies) > 0 {
		return cookies, nil
	}
	if len(text) > minBareTokenLen && bareTokenPattern.MatchString(text) {
		return map[string]string{"hatch_sess": text}, nil
	}
	return nil, errors.New("cannot recognize the cookie format")
}

func parseJSONCookies(text string) (map[string]string, error) {
	var parsed any
	if err := json.Unmarshal([]byte(text), &parsed); err != nil {
		return nil, errors.New("cookie input looks like JSON but cannot be parsed")
	}
	switch value := parsed.(type) {
	case []any:
		return fromCookieArray(value), nil
	case map[string]any:
		switch cookies := value["cookies"].(type) {
		case []any:
			return fromCookieArray(cookies), nil
		case map[string]any:
			return fromMap(cookies), nil
		}
		return fromMap(value), nil
	}
	return nil, errors.New("cannot recognize the cookie format")
}

// parseNetscapeCookies reads a cookies.txt export. ok is false when the text
// has no tab-separated lines and so is not in that format.
func parseNetscapeCookies(text string) (cookies map[string]string, ok bool) {
	cookies = map[string]string{}
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(strings.TrimPrefix(line, "#HttpOnly_"))
		if line == "" || strings.HasPrefix(line, "#") || !strings.Contains(line, "\t") {
			continue
		}
		ok = true
		parts := strings.Split(line, "\t")
		if len(parts) < 7 || !httpx.IsMuseDomain(parts[0]) {
			continue
		}
		if name, value := strings.TrimSpace(parts[5]), strings.TrimSpace(parts[6]); name != "" && value != "" {
			cookies[name] = value
		}
	}
	return cookies, ok
}

func parseHeaderCookies(text string) map[string]string {
	// A line copied from the browser's request headers starts with "Cookie:"
	// (DevTools) or "cookie:" (HTTP/2 views); the name is not a cookie.
	if name, rest, ok := strings.Cut(text, ":"); ok && strings.EqualFold(strings.TrimSpace(name), "cookie") {
		text = rest
	}
	out := map[string]string{}
	for _, part := range strings.Split(text, ";") {
		if eq := strings.IndexByte(part, '='); eq > 0 {
			if name, value := strings.TrimSpace(part[:eq]), strings.TrimSpace(part[eq+1:]); name != "" && value != "" {
				out[name] = value
			}
		}
	}
	return out
}
