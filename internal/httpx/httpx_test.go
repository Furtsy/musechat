package httpx

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestRedactedURL(t *testing.T) {
	got := redactedURL("https://hatch.metaaivm.com/v1/noise?vm_id=x&auth_token=secret#frag")
	want := "https://hatch.metaaivm.com/v1/noise"
	if got != want {
		t.Fatalf("redactedURL() = %q, want %q", got, want)
	}
}

func TestResponseBodyLimit(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("x", maxBodyBytes+1)))
	}))
	defer server.Close()
	if _, err := New(nil, "").JSON("GET", server.URL, nil, nil, 0); err == nil {
		t.Fatal("oversized response was accepted")
	}
}

func TestIsMuseURL(t *testing.T) {
	cases := map[string]bool{
		"https://muse.ai/":           true,
		"https://sub.muse.ai/api":    true,
		"http://muse.ai/":            false,
		"https://muse.ai.evil.test/": false,
		"https://evil.test/muse.ai/": false,
	}
	for raw, want := range cases {
		if got := IsMuseURL(raw); got != want {
			t.Fatalf("IsMuseURL(%q) = %v, want %v", raw, got, want)
		}
	}
}

func TestJSONResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()
	response, err := New(nil, "").JSON("GET", server.URL, nil, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !response.OK || response.Data.(map[string]any)["ok"] != true {
		t.Fatalf("response = %#v", response)
	}
}

func TestCookieJarParsing(t *testing.T) {
	client := New(map[string]string{"old": "1"}, "")
	header := http.Header{}
	header.Add("Set-Cookie", "hatch_sess=abc; Path=/; HttpOnly")
	header.Add("Set-Cookie", "old=; Max-Age=0; Path=/")
	response := &http.Response{Header: header}
	client.setCookiesFrom(response, "https://muse.ai/")
	if client.Cookies["hatch_sess"] != "abc" {
		t.Fatalf("cookies = %#v", client.Cookies)
	}
	if _, ok := client.Cookies["old"]; ok {
		t.Fatalf("expired cookie survived: %#v", client.Cookies)
	}
}

func TestJSONDoesNotMutateCallerHeaders(t *testing.T) {
	var contentType string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		contentType = r.Header.Get("content-type")
	}))
	defer server.Close()
	headers := map[string]string{"x-test": "1"}
	if _, err := New(nil, "").JSON("POST", server.URL, map[string]any{"a": 1}, headers, 0); err != nil {
		t.Fatal(err)
	}
	if len(headers) != 1 {
		t.Fatalf("caller headers mutated: %#v", headers)
	}
	if contentType != "application/json" {
		t.Fatalf("content-type = %q", contentType)
	}
}

func TestIsMuseDomain(t *testing.T) {
	cases := map[string]bool{
		"":              true,
		".muse.ai":      true,
		" MUSE.ai ":     true,
		"a.muse.ai":     true,
		"evilmuse.ai":   false,
		"muse.ai.evil":  false,
		"example.com":   false,
		".example.com.": false,
	}
	for domain, want := range cases {
		if got := IsMuseDomain(domain); got != want {
			t.Fatalf("IsMuseDomain(%q) = %v, want %v", domain, got, want)
		}
	}
}

func TestCookieHeaderIsSortedAndSkipsEmpty(t *testing.T) {
	client := New(map[string]string{"b": "2", "a": "1", "c": ""}, "")
	if got := client.cookieHeader(); got != "a=1; b=2" {
		t.Fatalf("cookieHeader = %q", got)
	}
}

func TestTooManyRedirects(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/again", http.StatusFound)
	}))
	defer server.Close()
	if _, err := New(nil, "").Do("GET", server.URL, nil, nil, 0); err == nil {
		t.Fatal("redirect loop was followed forever")
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestClientUsesItsTransport(t *testing.T) {
	var seen string
	c := New(map[string]string{"hatch_sess": "abc"}, "")
	c.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		seen = r.URL.Host
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("pong")), Header: http.Header{}, Request: r}, nil
	})
	resp, err := c.Do("GET", "https://muse.ai/ping", nil, nil, time.Second)
	if err != nil || resp.Text != "pong" || seen != "muse.ai" {
		t.Fatalf("resp=%+v err=%v seen=%q", resp, err, seen)
	}
}

func TestProxyTransport(t *testing.T) {
	transport, err := ProxyTransport("http://127.0.0.1:8080")
	if err != nil {
		t.Fatal(err)
	}
	httpTransport, ok := transport.(*http.Transport)
	if !ok {
		t.Fatalf("transport type = %T", transport)
	}
	req, _ := http.NewRequest("GET", "https://muse.ai/api/model", nil)
	proxyURL, err := httpTransport.Proxy(req)
	if err != nil || proxyURL == nil || proxyURL.String() != "http://127.0.0.1:8080" {
		t.Fatalf("proxy = %v, %v", proxyURL, err)
	}
	for _, bad := range []string{"", "127.0.0.1:8080", "socks5://127.0.0.1:1080", "http://"} {
		if _, err := ProxyTransport(bad); err == nil {
			t.Errorf("ProxyTransport(%q) should fail", bad)
		}
	}
}

func TestRedactProxyHidesUsernameOnlyCredentials(t *testing.T) {
	for _, raw := range []string{
		"http://SUPERSECRETTOKEN@proxy.local:8080",
		"https://SUPERSECRETTOKEN@proxy.local:8080/path?x=1",
	} {
		got := RedactProxy(raw)
		if strings.Contains(got, "SUPERSECRETTOKEN") {
			t.Errorf("RedactProxy(%q) leaked the username token: %q", raw, got)
		}
		if !strings.Contains(got, "proxy.local:8080") {
			t.Errorf("RedactProxy(%q) lost the host: %q", raw, got)
		}
	}
	if got := RedactProxy("http://user:hunter2@proxy.local:8080"); strings.Contains(got, "user") || strings.Contains(got, "hunter2") {
		t.Errorf("RedactProxy leaked userinfo: %q", got)
	}
}

func TestProxyTransportErrorHidesCredentials(t *testing.T) {
	for _, bad := range []string{"http://user:hunter2%zz@host:8080", "user:hunter2@host:8080", "http:user:hunter2@host", "http://user:hunter2@host:notaport", "socks5://user:hunter2@host:1080"} {
		_, err := ProxyTransport(bad)
		if err == nil || strings.Contains(err.Error(), "hunter2") {
			t.Errorf("ProxyTransport(%q) error = %v", bad, err)
		}
	}
}

func TestRedirectOffMuseIsRefused(t *testing.T) {
	for _, tc := range []struct {
		from, to string
		refused  bool
	}{
		{"https://muse.ai/a", "https://evil.example/x?code=s3cret", true},
		{"https://muse.ai/a", "http://muse.ai/x?code=s3cret", true},
		{"https://muse.ai/a", "https://www.muse.ai/x", false},
		{"https://muse.ai/a", "/x", false},
		{"https://gw.metaaivm.com/a", "https://other.example/x", false},
	} {
		var seen []string
		c := New(nil, "")
		c.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
			seen = append(seen, r.URL.String())
			resp := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}, Request: r}
			if len(seen) == 1 {
				resp.StatusCode = http.StatusTemporaryRedirect
				resp.Header.Set("Location", tc.to)
			}
			return resp, nil
		})
		_, err := c.Do("POST", tc.from, []byte("body"), nil, time.Second)
		if tc.refused {
			if err == nil || strings.Contains(err.Error(), "s3cret") || len(seen) != 1 {
				t.Errorf("%s -> %s: err = %v, requests = %v", tc.from, tc.to, err, seen)
			}
		} else if err != nil || len(seen) != 2 {
			t.Errorf("%s -> %s: err = %v, requests = %v", tc.from, tc.to, err, seen)
		}
	}
}

func TestErrorsHideQuerySecrets(t *testing.T) {
	c := New(nil, "")
	c.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, context.DeadlineExceeded })
	_, err := c.Do("GET", "https://muse.ai/x?auth_token=s3cret", nil, nil, time.Second)
	if !errors.Is(err, context.DeadlineExceeded) || strings.Contains(err.Error(), "s3cret") {
		t.Errorf("transport error = %v", err)
	}
	c.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, io.EOF })
	_, err = c.Do("GET", "https://muse.ai/x?auth_token=s3cret", nil, nil, time.Second)
	var netErr net.Error
	if !errors.As(err, &netErr) || strings.Contains(err.Error(), "s3cret") {
		t.Errorf("EOF is no longer a network error: %v", err)
	}
	if _, err := c.Do("GET", "https://muse.ai/%zz?auth_token=s3cret", nil, nil, time.Second); err == nil || strings.Contains(err.Error(), "s3cret") {
		t.Errorf("request error = %v", err)
	}
	c.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusFound, Body: http.NoBody, Header: http.Header{"Location": {"https://muse.ai/%zz?auth_token=s3cret"}}, Request: r}, nil
	})
	if _, err := c.Do("GET", "https://muse.ai/x", nil, nil, time.Second); err == nil || strings.Contains(err.Error(), "s3cret") {
		t.Errorf("redirect error = %v", err)
	}
}
