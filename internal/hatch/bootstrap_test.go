package hatch

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/Furtsy/musechat/internal/httpx"
	"github.com/Furtsy/musechat/internal/state"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func jsonHTTP(req *http.Request, status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Status:     http.StatusText(status),
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    req,
	}
}

func htmlHTTP(req *http.Request, status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Status:     http.StatusText(status),
		Header:     http.Header{"Content-Type": []string{"text/html"}},
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    req,
	}
}

func TestBootstrapCachedFastPathSkipsHomepage(t *testing.T) {
	st := &state.State{
		AccessToken: "token",
		Cookies:     map[string]string{"hatch_sess": "sess"},
		VMID:        "abc-123",
		GatewayURL:  "wss://abc-123.metaaivm.com",
		AuthToken:   "cached-token",
		NotaryToken: "cached-notary",
	}
	var paths []string
	var tokenBody map[string]any
	client := httpx.New(st.Cookies, st.AccessToken)
	client.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		paths = append(paths, req.URL.Path)
		switch req.URL.Path {
		case "/":
			return htmlHTTP(req, 200, "<html>homepage should not be fetched</html>"), nil
		case "/api/hatch/vm/wake":
			return jsonHTTP(req, 200, `{"ok":true}`), nil
		case "/api/hatch/token":
			_ = json.NewDecoder(req.Body).Decode(&tokenBody)
			return jsonHTTP(req, 200, `{"token":"fresh-token","notary_token":"fresh-notary"}`), nil
		default:
			return jsonHTTP(req, 404, `{"error":"unexpected"}`), nil
		}
	})

	info, err := BootstrapContext(context.Background(), st, client, nil)
	if err != nil {
		t.Fatalf("BootstrapContext: %v", err)
	}
	for _, path := range paths {
		if path == "/" {
			t.Fatalf("cached bootstrap fetched the homepage: %v", paths)
		}
	}
	if info.VMID != "abc-123" || info.GatewayURL != "wss://abc-123.metaaivm.com/" {
		t.Fatalf("info = %#v", info)
	}
	if info.AuthToken != "fresh-token" || info.NotaryToken != "fresh-notary" {
		t.Fatalf("tokens = %q/%q", info.AuthToken, info.NotaryToken)
	}
	if !strings.Contains(info.WSURL, "vm_id=abc-123") || !strings.Contains(info.WSURL, "auth_token=fresh-token") ||
		!strings.Contains(info.WSURL, "notary_token=fresh-notary") {
		t.Fatalf("ws url = %q", info.WSURL)
	}
	if info.Cookies["hatch_sess"] != "sess" || tokenBody["vmName"] != "abc-123" ||
		tokenBody["vmAddress"] != "wss://abc-123.metaaivm.com/" {
		t.Fatalf("cookies=%v tokenBody=%v", info.Cookies, tokenBody)
	}
}

func TestBootstrapCachedTokenAPIFailureFallsBackToHomepage(t *testing.T) {
	st := &state.State{
		AccessToken: "token",
		Cookies:     map[string]string{"hatch_sess": "sess"},
		VMID:        "abc-123",
		GatewayURL:  "wss://abc-123.metaaivm.com/",
		AuthToken:   "cached-token",
		NotaryToken: "cached-notary",
	}
	homepageCalls := 0
	tokenCalls := 0
	var wakeIDs []string
	client := httpx.New(st.Cookies, st.AccessToken)
	client.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/":
			homepageCalls++
			page := `<script>self.__next_f.push([1,"{\"gatewayUrl\":\"wss://vm-9.metaaivm.com/\",\"vmName\":\"vm-9\",\"authToken\":\"page-token\",\"notaryToken\":\"page-notary\"}"])</script>`
			return htmlHTTP(req, 200, page), nil
		case "/api/hatch/vm/wake":
			var body map[string]any
			_ = json.NewDecoder(req.Body).Decode(&body)
			vmID, _ := body["vm_id"].(string)
			wakeIDs = append(wakeIDs, vmID)
			return jsonHTTP(req, 200, `{"ok":true}`), nil
		case "/api/hatch/token":
			tokenCalls++
			if tokenCalls == 1 {
				return jsonHTTP(req, 503, `{"error":"unavailable"}`), nil
			}
			return jsonHTTP(req, 200, `{"token":"fresh-token","notary_token":"fresh-notary"}`), nil
		case "/api/hatch/noise-notary-token":
			return jsonHTTP(req, 200, `{"notaryToken":"fresh-notary"}`), nil
		default:
			return jsonHTTP(req, 404, `{}`), nil
		}
	})
	info, err := BootstrapContext(context.Background(), st, client, nil)
	if err != nil {
		t.Fatalf("BootstrapContext: %v", err)
	}
	if homepageCalls != 1 {
		t.Fatalf("homepage calls = %d, want fallback to homepage", homepageCalls)
	}
	if len(wakeIDs) != 2 || wakeIDs[0] != "abc-123" || wakeIDs[1] != "vm-9" {
		t.Fatalf("wake vms = %v, want cached then page VM", wakeIDs)
	}
	if tokenCalls != 2 {
		t.Fatalf("token calls = %d, want 2", tokenCalls)
	}
	if info.VMID != "vm-9" || info.AuthToken != "fresh-token" || info.NotaryToken != "fresh-notary" {
		t.Fatalf("info = %#v", info)
	}
	if strings.Contains(info.WSURL, "cached-token") || strings.Contains(info.WSURL, "cached-notary") {
		t.Fatalf("ws url kept stale cached tokens: %q", info.WSURL)
	}
}

func TestBootstrapCachedOmitsStaleNotaryWhenNotaryTokenFails(t *testing.T) {
	st := &state.State{
		AccessToken: "token",
		Cookies:     map[string]string{"hatch_sess": "sess"},
		VMID:        "abc-123",
		GatewayURL:  "wss://abc-123.metaaivm.com/",
		AuthToken:   "cached-token",
		NotaryToken: "cached-notary",
	}
	homepage := false
	client := httpx.New(st.Cookies, st.AccessToken)
	client.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/":
			homepage = true
			return htmlHTTP(req, 200, "unexpected"), nil
		case "/api/hatch/vm/wake":
			return jsonHTTP(req, 200, `{"ok":true}`), nil
		case "/api/hatch/token":
			return jsonHTTP(req, 200, `{"token":"fresh-token"}`), nil
		case "/api/hatch/noise-notary-token":
			return jsonHTTP(req, 503, `{"error":"unavailable"}`), nil
		default:
			return jsonHTTP(req, 404, `{}`), nil
		}
	})
	info, err := BootstrapContext(context.Background(), st, client, nil)
	if err != nil {
		t.Fatalf("BootstrapContext: %v", err)
	}
	if homepage {
		t.Fatal("fresh token should not need the homepage")
	}
	if info.AuthToken != "fresh-token" || info.NotaryToken != "" {
		t.Fatalf("tokens = %q/%q, want fresh token and no stale notary", info.AuthToken, info.NotaryToken)
	}
	if strings.Contains(info.WSURL, "notary_token=") || strings.Contains(info.WSURL, "cached") {
		t.Fatalf("ws url kept stale notary: %q", info.WSURL)
	}
}

func TestBootstrapCachedFailureFallsBackToHomepage(t *testing.T) {
	st := &state.State{
		AccessToken: "token",
		Cookies:     map[string]string{"hatch_sess": "sess"},
		VMID:        "stale-vm",
		GatewayURL:  "wss://stale-vm.metaaivm.com/",
	}
	homepageCalls := 0
	wakeCalls := 0
	client := httpx.New(st.Cookies, st.AccessToken)
	client.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/":
			homepageCalls++
			page := `<script>self.__next_f.push([1,"{\"gatewayUrl\":\"wss://vm-9.metaaivm.com/\",\"vmName\":\"vm-9\",\"authToken\":\"page-token\"}"])</script>`
			return htmlHTTP(req, 200, page), nil
		case "/api/hatch/vm/wake":
			wakeCalls++
			if wakeCalls == 1 {
				return jsonHTTP(req, 500, `{"error":"wake failed"}`), nil
			}
			return jsonHTTP(req, 200, `{"ok":true}`), nil
		case "/api/hatch/token":
			return jsonHTTP(req, 200, `{"token":"fresh-token","notary_token":"fresh-notary"}`), nil
		case "/api/hatch/noise-notary-token":
			return jsonHTTP(req, 200, `{"notaryToken":"fresh-notary"}`), nil
		default:
			return jsonHTTP(req, 404, `{}`), nil
		}
	})
	info, err := BootstrapContext(context.Background(), st, client, nil)
	if err != nil {
		t.Fatalf("BootstrapContext: %v", err)
	}
	if homepageCalls != 1 || wakeCalls != 2 {
		t.Fatalf("homepage calls = %d, wake calls = %d", homepageCalls, wakeCalls)
	}
	if info.VMID != "vm-9" || info.GatewayURL != "wss://vm-9.metaaivm.com/" || info.AuthToken != "fresh-token" {
		t.Fatalf("info = %#v", info)
	}
}

func TestBootstrapCachedAuthFailureIsReturned(t *testing.T) {
	st := &state.State{
		AccessToken: "token",
		Cookies:     map[string]string{"hatch_sess": "sess"},
		VMID:        "abc-123",
		GatewayURL:  "wss://abc-123.metaaivm.com/",
	}
	client := httpx.New(st.Cookies, st.AccessToken)
	client.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return jsonHTTP(req, 403, `{"error":"forbidden"}`), nil
	})
	_, err := BootstrapContext(context.Background(), st, client, nil)
	if !errors.Is(err, ErrSessionInvalid) {
		t.Fatalf("err = %v, want ErrSessionInvalid", err)
	}
}

func TestBootstrapRequiresLogin(t *testing.T) {
	st := &state.State{Cookies: map[string]string{}}
	_, err := BootstrapContext(context.Background(), st, nil, nil)
	if !errors.Is(err, ErrNotLoggedIn) {
		t.Fatalf("err = %v, want ErrNotLoggedIn", err)
	}
}
