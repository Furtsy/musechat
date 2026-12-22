// Package httpx is a small HTTP client with a cookie jar and Chrome-like
// defaults. Muse rejects some native-auth calls unless the Sec-Fetch-* headers
// look like a same-origin browser request. Redirects are manual so credentials
// are never forwarded to a non-Muse host.
package httpx

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

const UserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 " +
	"(KHTML, like Gecko) Chrome/153.0.0.0 Safari/537.36"

const defaultAccept = "text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,*/*;q=0.8"

const (
	chromeUA       = `"Google Chrome";v="153", "Not_A Brand";v="8", "Chromium";v="153"`
	chromeMobile   = "?0"
	chromePlatform = `"Windows"`
	maxBodyBytes   = 16 << 20

	defaultTimeout     = 25 * time.Second
	maxRedirects       = 8
	redirectDrainLimit = 1 << 20
)

// redactedURL keeps the origin and path but drops the query, which can carry
// gateway auth tokens.
func redactedURL(rawURL string) string {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return "<invalid url>"
	}
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return parsed.String()
}

// redactError hides the query of the URL that a *url.Error repeats. It stays a
// *url.Error because callers classify network failures by type. net/http also quotes a Location header it
// cannot parse.
func redactError(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		if strings.HasPrefix(urlErr.Err.Error(), "failed to parse Location header") {
			return errors.New("invalid redirect")
		}
		return &url.Error{Op: urlErr.Op, URL: redactedURL(urlErr.URL), Err: urlErr.Err}
	}
	return err
}

// Client stores cookies and an optional bearer token for muse.ai.
type Client struct {
	Cookies     map[string]string
	AccessToken string
	Timeout     time.Duration
	UserAgent   string
	// Transport carries the requests; nil means http.DefaultTransport.
	Transport http.RoundTripper
}

// Response is a fully buffered HTTP response.
type Response struct {
	Status int
	OK     bool
	Header http.Header
	Body   []byte
	Text   string
	Data   any
	URL    string
}

// New creates a client with a copy of cookies.
func New(cookies map[string]string, accessToken string) *Client {
	copied := make(map[string]string, len(cookies))
	maps.Copy(copied, cookies)
	return &Client{Cookies: copied, AccessToken: accessToken, Timeout: defaultTimeout, UserAgent: UserAgent}
}

const hiddenProxy = "[invalid proxy URL hidden]"

// RedactProxy hides proxy credentials before a URL is displayed or logged. A
// URL whose credentials cannot be told apart from the rest is hidden entirely.
func RedactProxy(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil {
		return hiddenProxy
	}
	if strings.Contains(raw, "@") && (parsed.User == nil || strings.Contains(parsed.Path+parsed.RawQuery+parsed.Fragment, "@")) {
		return hiddenProxy
	}
	if parsed.User != nil {
		parsed.User = url.User("***")
	}
	return parsed.String()
}

// ProxyTransport returns the default transport with an explicit proxy. The
// clone keeps timeouts and HTTP/2 support; without a proxy the standard
// environment variables (HTTPS_PROXY and friends) already apply.
func ProxyTransport(raw string) (http.RoundTripper, error) {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return nil, fmt.Errorf("proxy must be an http:// or https:// URL, not %q", RedactProxy(raw))
	}
	base, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return nil, errors.New("httpx: default transport is not *http.Transport")
	}
	transport := base.Clone()
	transport.Proxy = http.ProxyURL(parsed)
	return transport, nil
}

// IsMuseURL reports whether rawURL is an HTTPS muse.ai origin.
func IsMuseURL(rawURL string) bool {
	parsed, err := url.Parse(rawURL)
	return err == nil && isMuseHTTPS(parsed)
}

func isMuseHTTPS(u *url.URL) bool {
	return u.Scheme == "https" && isMuseHost(strings.ToLower(u.Hostname()))
}

func isMuseHost(host string) bool {
	return host == "muse.ai" || strings.HasSuffix(host, ".muse.ai")
}

// IsMuseDomain reports whether a cookie domain belongs to muse.ai. A leading
// dot is ignored and an empty domain (a host-only cookie) counts as Muse.
func IsMuseDomain(domain string) bool {
	domain = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(domain)), ".")
	return domain == "" || isMuseHost(domain)
}

func (c *Client) cookieHeader() string {
	names := make([]string, 0, len(c.Cookies))
	for name, value := range c.Cookies {
		if value != "" {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	var header strings.Builder
	for i, name := range names {
		if i > 0 {
			header.WriteString("; ")
		}
		header.WriteString(name)
		header.WriteByte('=')
		header.WriteString(c.Cookies[name])
	}
	return header.String()
}

func (c *Client) setCookiesFrom(response *http.Response, current string) {
	if !IsMuseURL(current) {
		return
	}
	now := time.Now()
	for _, cookie := range response.Cookies() {
		if !IsMuseDomain(cookie.Domain) {
			continue
		}
		if cookie.Value == "" || cookie.MaxAge < 0 || (!cookie.Expires.IsZero() && !cookie.Expires.After(now)) {
			delete(c.Cookies, cookie.Name)
			continue
		}
		c.Cookies[cookie.Name] = cookie.Value
	}
}

// headerWithoutCredentials drops caller-supplied credentials: the client adds
// its own only for Muse origins.
func headerWithoutCredentials(headers map[string]string) map[string]string {
	out := make(map[string]string, len(headers))
	for key, value := range headers {
		if lower := strings.ToLower(key); lower == "cookie" || lower == "authorization" {
			continue
		}
		out[key] = value
	}
	return out
}

func isRedirect(status int) bool {
	switch status {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther,
		http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		return true
	}
	return false
}

// buildRequest applies the browser-like defaults, the caller's headers and, for
// Muse origins only, the session cookies and bearer token.
func (c *Client) buildRequest(ctx context.Context, method, target string, body []byte, headers map[string]string) (*http.Request, error) {
	var reader io.Reader
	if method != http.MethodGet && method != http.MethodHead && body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		return nil, fmt.Errorf("http: %w", redactError(err))
	}
	req.Header.Set("user-agent", c.UserAgent)
	req.Header.Set("accept", defaultAccept)
	req.Header.Set("accept-language", "en-US,en;q=0.9")
	req.Header.Set("sec-ch-ua", chromeUA)
	req.Header.Set("sec-ch-ua-mobile", chromeMobile)
	req.Header.Set("sec-ch-ua-platform", chromePlatform)
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	if isMuseHTTPS(req.URL) {
		if cookie := c.cookieHeader(); cookie != "" {
			req.Header.Set("cookie", cookie)
		}
		if c.AccessToken != "" {
			req.Header.Set("authorization", "Bearer "+c.AccessToken)
		}
	}
	return req, nil
}

// Do sends a request and follows redirects manually.
func (c *Client) Do(method, rawURL string, body []byte, headers map[string]string, timeout time.Duration) (*Response, error) {
	return c.DoContext(context.Background(), method, rawURL, body, headers, timeout)
}

// DoContext is Do that aborts when ctx is done.
func (c *Client) DoContext(ctx context.Context, method, rawURL string, body []byte, headers map[string]string, timeout time.Duration) (*Response, error) {
	if timeout <= 0 {
		timeout = c.Timeout
	}
	httpClient := &http.Client{
		Transport: c.Transport,
		Timeout:   timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	headers = headerWithoutCredentials(headers)
	current := rawURL
	method = strings.ToUpper(method)
	for hop := 0; hop < maxRedirects; hop++ {
		req, err := c.buildRequest(ctx, method, current, body, headers)
		if err != nil {
			return nil, err
		}
		resp, err := httpClient.Do(req)
		if err != nil {
			return nil, fmt.Errorf("http: %s %s: %w", method, redactedURL(current), redactError(err))
		}
		c.setCookiesFrom(resp, current)

		location := resp.Header.Get("location")
		if !isRedirect(resp.StatusCode) || location == "" {
			return c.finish(resp, current)
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, redirectDrainLimit))
		_ = resp.Body.Close()
		next, err := url.Parse(location)
		if err != nil {
			return nil, fmt.Errorf("http: invalid redirect: %w", redactError(err))
		}
		target := req.URL.ResolveReference(next)
		if isMuseHTTPS(req.URL) && !isMuseHTTPS(target) {
			return nil, fmt.Errorf("http: refusing to follow a redirect from %s to %s", redactedURL(current), redactedURL(target.String()))
		}
		current = target.String()
		if resp.StatusCode == http.StatusSeeOther ||
			((resp.StatusCode == http.StatusMovedPermanently || resp.StatusCode == http.StatusFound) && method == http.MethodPost) {
			method = http.MethodGet
			body = nil
		}
	}
	return nil, fmt.Errorf("http: too many redirects (more than %d)", maxRedirects)
}

func (c *Client) finish(resp *http.Response, current string) (*Response, error) {
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes+1))
	_ = resp.Body.Close()
	if err != nil {
		return nil, fmt.Errorf("http: read response: %w", err)
	}
	if len(body) > maxBodyBytes {
		return nil, fmt.Errorf("http: response from %s exceeds %d bytes", redactedURL(current), maxBodyBytes)
	}
	text := string(body)
	var data any
	trimmed := strings.TrimSpace(text)
	if trimmed != "" && (strings.Contains(strings.ToLower(resp.Header.Get("content-type")), "json") ||
		strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[")) {
		var parsed any
		if json.Unmarshal(body, &parsed) == nil {
			data = parsed
		}
	}
	return &Response{
		Status: resp.StatusCode,
		OK:     resp.StatusCode >= http.StatusOK && resp.StatusCode < http.StatusMultipleChoices,
		Header: resp.Header,
		Body:   body,
		Text:   text,
		Data:   data,
		URL:    current,
	}, nil
}

// JSON sends a JSON request. A nil body sends no body at all.
func (c *Client) JSON(method, rawURL string, body any, headers map[string]string, timeout time.Duration) (*Response, error) {
	return c.JSONContext(context.Background(), method, rawURL, body, headers, timeout)
}

// JSONContext is JSON that aborts when ctx is done.
func (c *Client) JSONContext(ctx context.Context, method, rawURL string, body any, headers map[string]string, timeout time.Duration) (*Response, error) {
	var payload []byte
	if body != nil {
		var err error
		if payload, err = json.Marshal(body); err != nil {
			return nil, fmt.Errorf("http: encode request: %w", err)
		}
		withType := make(map[string]string, len(headers)+1)
		maps.Copy(withType, headers)
		withType["content-type"] = "application/json"
		headers = withType
	}
	return c.DoContext(ctx, method, rawURL, payload, headers, timeout)
}

// APIHeaders are the browser-ish headers used for muse.ai API calls.
func APIHeaders() map[string]string {
	return map[string]string{
		"accept":         "*/*",
		"origin":         "https://muse.ai",
		"referer":        "https://muse.ai/",
		"sec-fetch-site": "same-origin",
		"sec-fetch-mode": "cors",
		"sec-fetch-dest": "empty",
	}
}

// AuthHeaders are the headers required by the native login flow.
func AuthHeaders(waterfallID string) map[string]string {
	headers := APIHeaders()
	headers["x-hatch-waterfall-id"] = waterfallID
	return headers
}
