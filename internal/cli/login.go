package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/Furtsy/musechat/internal/accounts"
	"github.com/Furtsy/musechat/internal/auth"
	"github.com/Furtsy/musechat/internal/browser"
	"github.com/Furtsy/musechat/internal/hatch"
	"github.com/Furtsy/musechat/internal/httpx"
	"github.com/Furtsy/musechat/internal/state"
	"github.com/Furtsy/musechat/internal/textutil"
)

const (
	maxStdinCookieBytes = 16 << 20 // a whole-browser cookies.txt export fits
	defaultRegion       = "US"
)

const signInMenu = "How do you want to sign in?\n" +
	"  1) Browser (recommended) — use your default browser session\n" +
	"  2) Email or phone one-time code\n" +
	"  3) Paste a cookie\n" +
	"Choice [1]: "

func applyBootstrap(st *state.State, info hatch.BootstrapInfo) {
	st.VMID = info.VMID
	st.GatewayURL = info.GatewayURL
	st.AuthToken = info.AuthToken
	st.NotaryToken = info.NotaryToken
	if info.Cookies != nil {
		st.Cookies = info.Cookies
	}
}

// loginResult is the --json output of a login: the public session summary plus
// whether the account was already saved (its profile was refreshed, not added).
type loginResult struct {
	state.Public
	AlreadySaved bool `json:"already_saved"`
}

// savedNote is the line appended to a login message after the account is saved.
func savedNote(info accounts.Info) string {
	label := textutil.Safe(info.Label)
	if info.AlreadySaved {
		return "  Already saved, session refreshed: " + label + "\n"
	}
	return "  Account saved: " + label + "\n"
}

// announceLogin registers the saved account and prints the outcome. A login to
// an account that is already saved refreshes that profile instead of adding one.
func announceLogin(f flags, saved state.State, message string) {
	info, err := accounts.EnsureActive(f.value("label"))
	if err == nil {
		message += savedNote(info)
	}
	printResult(f, loginResult{Public: state.PublicState(saved), AlreadySaved: err == nil && info.AlreadySaved}, "%s", message)
}

// newProxyHTTPClient creates the httpx client used by login and doctor. The
// config.toml proxy is applied only when non-empty; otherwise the standard
// environment proxy variables (HTTPS_PROXY and friends) still apply.
func newProxyHTTPClient(cookies map[string]string, accessToken, proxy string) (*httpx.Client, error) {
	client := httpx.New(cookies, accessToken)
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

// bootstrapCookieSession builds a fresh identity from session cookies and
// bootstraps it against the Muse VM. The caller saves the result.
func bootstrapCookieSession(st *state.State, cookies map[string]string, proxy string, log func(string, string)) (state.State, error) {
	candidate := state.Clear(*st)
	candidate.Cookies = cookies
	httpClient, err := newProxyHTTPClient(candidate.Cookies, "", proxy)
	if err != nil {
		return candidate, err
	}
	info, err := hatch.Bootstrap(&candidate, httpClient, log)
	if err != nil {
		return candidate, err
	}
	applyBootstrap(&candidate, info)
	if candidate.ViewerID == "" {
		candidate.ViewerID = auth.FetchViewerID(httpClient)
	}
	return candidate, nil
}

func completeCookieLogin(st *state.State, cookies map[string]string, f flags, p painter, log func(string, string)) error {
	log("Verifying the Muse session...", "")
	candidate, err := bootstrapCookieSession(st, cookies, f.cfg.Proxy, log)
	if err != nil {
		return err
	}
	if err := state.Save(&candidate); err != nil {
		return err
	}
	announceLogin(f, candidate, fmt.Sprintf("%s Session works. Muse VM: %s\n", p.paint("green", "✓"), p.paint("cyan", textutil.Safe(candidate.VMID))))
	return nil
}

func loginWithCookieInput(st *state.State, input string, f flags, p painter, log func(string, string)) error {
	cookies, err := auth.ParseCookieInput(input)
	if err != nil {
		return err
	}
	if cookies[sessionCookie] == "" {
		return errors.New("the imported cookies do not contain hatch_sess")
	}
	return completeCookieLogin(st, cookies, f, p, log)
}

func loginWithBrowser(st *state.State, f flags, p painter, log func(string, string)) error {
	ctx, stop := browser.NotifyContext(context.Background())
	defer stop()
	cookies, err := browser.Login(ctx, func(message string) { log(message, "") })
	if err != nil {
		return err
	}
	return completeCookieLogin(st, cookies, f, p, log)
}

var errLoginNeedsTerminal = usagef("login needs a terminal; use --cookie-stdin (or --cookies-file) for non-interactive login")

// loginCommand signs in. rest holds the arguments after the command name; the
// first one, if any, is the email or phone to send the code to.
func loginCommand(st *state.State, f flags, rest []string, p painter, log func(string, string)) error {
	if st.LoggedIn() {
		_, _ = accounts.EnsureActive("")
	}
	if f.has("browser") {
		return loginWithBrowser(st, f, p, log)
	}
	cookieInput, err := cookieInputFromFlags(f)
	if err != nil {
		return err
	}
	if f.value("cookie") != "" {
		_, _ = fmt.Fprintln(os.Stderr, "hint: --cookie is visible to other local users via ps and shell history; prefer --cookie-stdin or --cookies-file.")
	}
	if cookieInput != "" {
		return loginWithCookieInput(st, cookieInput, f, p, log)
	}

	contact := contactFromFlags(f, rest)
	if contact == "" && isTTY(os.Stdin) {
		handled, err := chooseSignInMethod(st, f, p, log)
		if handled || err != nil {
			return err
		}
	}
	if contact == "" && !isTTY(os.Stdin) {
		return errLoginNeedsTerminal
	}
	if contact == "" {
		if contact, err = askLine("Email or phone: "); err != nil {
			return err
		}
	}
	return otpLogin(st, f, p, log, contact)
}

func cookieInputFromFlags(f flags) (string, error) {
	cookieInput := f.value("cookie")
	if f.has("cookie-stdin") {
		data, err := io.ReadAll(io.LimitReader(os.Stdin, maxStdinCookieBytes+1))
		if err != nil {
			return "", fmt.Errorf("cannot read cookie from stdin: %w", err)
		}
		if len(data) > maxStdinCookieBytes {
			return "", usagef("cookie input on stdin is larger than %d KiB; export only the Muse cookies", maxStdinCookieBytes>>10)
		}
		cookieInput = string(data)
	}
	if filename := f.value("cookies-file"); cookieInput == "" && filename != "" {
		data, err := readCapped(filename, maxStdinCookieBytes)
		if err != nil {
			return "", fmt.Errorf("cannot read cookies file: %w", err)
		}
		if len(data) > maxStdinCookieBytes {
			return "", usagef("cookies file is larger than %d KiB; export only the Muse cookies", maxStdinCookieBytes>>10)
		}
		cookieInput = string(data)
	}
	return cookieInput, nil
}

func contactFromFlags(f flags, rest []string) string {
	contact := cmp.Or(f.value("email"), f.value("phone"))
	if contact == "" && len(rest) > 0 {
		contact = rest[0]
	}
	return contact
}

// chooseSignInMethod asks how to sign in. handled is false when the user picked
// the one-time-code flow, which the caller continues with.
func chooseSignInMethod(st *state.State, f flags, p painter, log func(string, string)) (handled bool, err error) {
	choice, err := askLine(signInMenu)
	if err != nil {
		return true, err
	}
	switch strings.TrimSpace(choice) {
	case "", "1":
		return true, loginWithBrowser(st, f, p, log)
	case "2":
		return false, nil
	case "3":
		input, err := askSecret("Cookie value or file path (hidden): ")
		if err != nil {
			return true, err
		}
		// A path typed here is not seen by a shell, so expand ~ ourselves;
		// "~/Downloads/cookies.txt" was otherwise sent as a cookie value.
		if path := state.ExpandHomeFromEnv(input); path != "" {
			if data, err := readCapped(path, maxStdinCookieBytes); err == nil {
				input = string(data)
			}
		}
		return true, loginWithCookieInput(st, input, f, p, log)
	default:
		return true, usagef("unknown sign-in choice %q", choice)
	}
}

func loginRegion(f flags) string {
	return cmp.Or(f.value("region"), os.Getenv("MUSE_REGION"), defaultRegion)
}

func otpLogin(st *state.State, f flags, p painter, log func(string, string), contact string) error {
	httpClient, err := newProxyHTTPClient(nil, "", f.cfg.Proxy)
	if err != nil {
		return err
	}
	token, viewerID, err := auth.NativeLogin(httpClient, contact, loginRegion(f), func() (string, error) {
		kind := "SMS"
		if auth.LooksLikeEmail(contact) {
			kind = "email"
		}
		return askLine(fmt.Sprintf("Code sent to %s. Enter the %s code: ", auth.MaskContact(contact), kind))
	}, func(message string) { log(message, "") })
	if err != nil {
		return recoverWithSessionCookie(st, f, p, log, httpClient.Cookies, err)
	}
	fresh := state.Clear(*st)
	fresh.Cookies = httpClient.Cookies
	fresh.AccessToken = token
	fresh.ViewerID = viewerID
	fresh.AccountName = contact
	if err := state.Save(&fresh); err != nil {
		return err
	}
	log("Login accepted. Connecting to your Muse VM...", "")
	bootstrapClient, err := newProxyHTTPClient(fresh.Cookies, fresh.AccessToken, f.cfg.Proxy)
	if err != nil {
		return err
	}
	info, err := hatch.Bootstrap(&fresh, bootstrapClient, log)
	if err != nil {
		return err
	}
	applyBootstrap(&fresh, info)
	if err := state.Save(&fresh); err != nil {
		return err
	}
	viewer := ""
	if fresh.ViewerID != "" {
		viewer = " as " + p.paint("bold", textutil.Safe(fresh.ViewerID))
	}
	announceLogin(f, fresh, fmt.Sprintf("%s Logged in%s.\n  VM: %s\n  Start chatting: %s\n",
		p.paint("green", "✓"), viewer, p.paint("cyan", textutil.Safe(fresh.VMID)), p.paint("bold", "musechat chat")))
	return nil
}

// recoverWithSessionCookie handles accounts that complete OTP confirmation but
// reject the session-level /api/auth/check call. If the flow already
// established a hatch_sess cookie, the cookie path is tried before giving up
// with loginErr.
func recoverWithSessionCookie(st *state.State, f flags, p painter, log func(string, string), cookies map[string]string, loginErr error) error {
	if cookies[sessionCookie] == "" {
		return loginErr
	}
	candidate, err := bootstrapCookieSession(st, cookies, f.cfg.Proxy, log)
	if err != nil {
		return loginErr
	}
	if err := state.Save(&candidate); err != nil {
		return err
	}
	announceLogin(f, candidate, fmt.Sprintf("%s Logged in with the session cookie.\n  VM: %s\n  Start chatting: %s\n",
		p.paint("green", "✓"), p.paint("cyan", textutil.Safe(candidate.VMID)), p.paint("bold", "musechat chat")))
	return nil
}
