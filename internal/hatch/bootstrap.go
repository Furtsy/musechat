package hatch

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/Furtsy/musechat/internal/httpx"
	"github.com/Furtsy/musechat/internal/id"
	"github.com/Furtsy/musechat/internal/state"
)

const appID = "hatch-web"

// ErrSessionInvalid and ErrNotLoggedIn mean the saved session needs `musechat login`.
var (
	ErrSessionInvalid = errors.New("the stored session is no longer valid; run `musechat login` again")
	ErrNotLoggedIn    = errors.New("not logged in; run `musechat login` first")
)

// BootstrapInfo is the result of resolving the VM and its WebSocket URL.
type BootstrapInfo struct {
	VMID        string
	GatewayURL  string
	AuthToken   string
	NotaryToken string
	WSURL       string
	Cookies     map[string]string
}

// Bootstrap resolves the gateway, wakes the VM and obtains the WS token.
func Bootstrap(st *state.State, client *httpx.Client, log LogFunc) (BootstrapInfo, error) {
	return BootstrapContext(context.Background(), st, client, log)
}

// BootstrapContext is Bootstrap that aborts its HTTP requests when ctx is done.
func BootstrapContext(ctx context.Context, st *state.State, client *httpx.Client, log LogFunc) (BootstrapInfo, error) {
	if log == nil {
		log = noLog
	}
	if st.AccessToken == "" && st.Cookies["hatch_sess"] == "" {
		return BootstrapInfo{}, ErrNotLoggedIn
	}
	log("Bootstrapping muse.ai session...", "")
	if info, ok, err := bootstrapFromCache(ctx, st, client, log); err != nil {
		return BootstrapInfo{}, err
	} else if ok {
		return info, nil
	}
	fields, err := resolvePageFields(ctx, client, log)
	if err != nil {
		return BootstrapInfo{}, err
	}
	gatewayURL, vmID, err := gatewayAndVM(fields)
	if err != nil {
		return BootstrapInfo{}, err
	}

	log(fmt.Sprintf("Waking VM %s...", vmID), "")
	if err := wakeVM(ctx, client, vmID); err != nil {
		return BootstrapInfo{}, err
	}
	token, notary, err := fetchTokens(ctx, client, fields, gatewayURL, vmID)
	if err != nil {
		return BootstrapInfo{}, err
	}
	return BootstrapInfo{
		VMID:        vmID,
		GatewayURL:  gatewayURL,
		AuthToken:   token,
		NotaryToken: notary,
		WSURL:       buildWSURL(vmID, token, notary),
		Cookies:     copyCookies(client.Cookies),
	}, nil
}

// bootstrapFromCache skips the muse.ai homepage when the state already knows
// the VM and gateway. It wakes the VM and fetches tokens directly. ok is false
// on a missing/invalid cached field or a non-auth failure so the caller can
// fall back to the full page bootstrap.
func bootstrapFromCache(ctx context.Context, st *state.State, client *httpx.Client, log LogFunc) (info BootstrapInfo, ok bool, err error) {
	if st == nil || st.VMID == "" || st.GatewayURL == "" {
		return BootstrapInfo{}, false, nil
	}
	gatewayURL := strings.TrimRight(st.GatewayURL, "/") + "/"
	if !ValidGateway(gatewayURL) {
		return BootstrapInfo{}, false, nil
	}
	vmID := st.VMID
	log(fmt.Sprintf("Waking VM %s...", vmID), "")
	if err := wakeVM(ctx, client, vmID); err != nil {
		if IsAuth(err) {
			return BootstrapInfo{}, false, err
		}
		log("Cached VM wake failed; refreshing muse.ai session...", "verbose")
		return BootstrapInfo{}, false, nil
	}
	// Do not seed cached tokens here: a stale token must not be accepted when
	// the token API fails. The cached path requires a fresh /api/hatch/token
	// response (and a fresh notary token, or none) or falls back to the page.
	fields := PageFields{
		GatewayURL: gatewayURL,
		VMName:     vmID,
	}
	token, notary, err := fetchTokens(ctx, client, fields, gatewayURL, vmID)
	if err != nil {
		if IsAuth(err) {
			return BootstrapInfo{}, false, err
		}
		log("Cached VM token fetch failed; refreshing muse.ai session...", "verbose")
		return BootstrapInfo{}, false, nil
	}
	return BootstrapInfo{
		VMID:        vmID,
		GatewayURL:  gatewayURL,
		AuthToken:   token,
		NotaryToken: notary,
		WSURL:       buildWSURL(vmID, token, notary),
		Cookies:     copyCookies(client.Cookies),
	}, true, nil
}

// gatewayAndVM validates the gateway URL from the page and names the VM.
func gatewayAndVM(fields PageFields) (gatewayURL, vmID string, err error) {
	if fields.GatewayURL == "" {
		return "", "", errors.New("cannot find a Muse VM gateway; run `musechat login` and try again")
	}
	gatewayURL = strings.TrimRight(fields.GatewayURL, "/") + "/"
	if !ValidGateway(gatewayURL) {
		return "", "", errors.New("the Muse page returned an untrusted gateway URL; refusing to continue")
	}
	vmID = fields.VMName
	if vmID == "" {
		vmID = VMIDFromGateway(gatewayURL)
	}
	if vmID == "" {
		return "", "", errors.New("cannot determine the Muse VM id")
	}
	return gatewayURL, vmID, nil
}

func buildWSURL(vmID, token, notary string) string {
	query := "vm_id=" + url.QueryEscape(vmID) +
		"&auth_token=" + url.QueryEscape(token) +
		"&app_id=" + appID +
		"&request_id=" + url.QueryEscape(id.New())
	if notary != "" {
		query += "&notary_token=" + url.QueryEscape(notary)
	}
	return defaultWSHost + "?" + query
}

// resolvePageFields loads the homepage, leasing a VM first when none is
// assigned to the account yet.
func resolvePageFields(ctx context.Context, client *httpx.Client, log LogFunc) (PageFields, error) {
	page, err := fetchPage(ctx, client)
	if err != nil {
		return PageFields{}, err
	}
	if IsAuthRejected(page.Status) && !page.OK {
		return PageFields{}, ErrSessionInvalid
	}
	fields := ParsePageFields(page.Text)
	if fields.GatewayURL != "" {
		return fields, nil
	}

	log("No VM assigned yet, requesting one...", "")
	lease, err := client.JSONContext(ctx, "POST", baseURL+"/api/hatch/lease-vm", map[string]any{"vmType": "standard"}, httpx.APIHeaders(), 0)
	if err != nil {
		return PageFields{}, err
	}
	if !lease.OK {
		if IsAuthRejected(lease.Status) {
			return PageFields{}, ErrSessionInvalid
		}
		return PageFields{}, fmt.Errorf("no Muse VM is assigned to this account (lease failed: HTTP %d); open https://muse.ai once in a browser, then retry", lease.Status)
	}
	page, err = fetchPage(ctx, client)
	if err != nil {
		return PageFields{}, err
	}
	return ParsePageFields(page.Text), nil
}

func wakeVM(ctx context.Context, client *httpx.Client, vmID string) error {
	wake, err := client.JSONContext(ctx, "POST", baseURL+"/api/hatch/vm/wake", map[string]any{
		"vm_id":              vmID,
		"retry_count":        0,
		"connect_attempt_id": id.New(),
	}, httpx.APIHeaders(), 0)
	if err != nil {
		return err
	}
	return wakeStatusError(wake.Status, wake.OK)
}

// fetchTokens prefers fresh tokens from the API and falls back only to fresh
// page fields (never to saved state, whose tokens may be stale). The notary
// token is optional.
func fetchTokens(ctx context.Context, client *httpx.Client, fields PageFields, gatewayURL, vmID string) (token, notary string, err error) {
	resp, err := client.JSONContext(ctx, "POST", baseURL+"/api/hatch/token", map[string]any{
		"vmAddress": gatewayURL,
		"vmName":    vmID,
	}, httpx.APIHeaders(), 0)
	if err != nil {
		return "", "", err
	}
	if resp.OK {
		body := mapOf(resp.Data)
		token = pickString(body, "token", "auth_token", "authToken")
		notary = pickString(body, "notary_token", "notaryToken")
	} else if IsAuthRejected(resp.Status) {
		return "", "", ErrSessionInvalid
	}
	token = cmp.Or(token, fields.AuthToken)
	if token == "" {
		return "", "", fmt.Errorf("cannot obtain a Muse auth token (HTTP %d)", resp.Status)
	}

	notary = cmp.Or(notary, fields.NotaryToken)
	if notary == "" {
		notaryResp, err := client.JSONContext(ctx, "POST", baseURL+"/api/hatch/noise-notary-token", map[string]any{"vmName": vmID}, httpx.APIHeaders(), 0)
		if err == nil && notaryResp.OK {
			notary = pickString(mapOf(notaryResp.Data), "notaryToken", "notary_token")
		}
	}
	return token, notary, nil
}

func wakeStatusError(status int, ok bool) error {
	if IsAuthRejected(status) {
		return ErrSessionInvalid
	}
	if !ok {
		return fmt.Errorf("Muse VM wake failed with HTTP %d", status) //nolint:staticcheck // Muse is a product name
	}
	return nil
}

// IsAuthRejected reports whether an HTTP status means Muse refused the session.
func IsAuthRejected(status int) bool {
	return status == http.StatusUnauthorized || status == http.StatusForbidden
}

func copyCookies(cookies map[string]string) map[string]string {
	out := make(map[string]string, len(cookies))
	for key, value := range cookies {
		out[key] = value
	}
	return out
}

func mapOf(value any) map[string]any {
	m, _ := value.(map[string]any)
	return m
}

func pickString(fields map[string]any, keys ...string) string {
	for _, key := range keys {
		if text, ok := fields[key].(string); ok && text != "" {
			return text
		}
	}
	return ""
}
