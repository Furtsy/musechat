package hatch

import (
	"context"
	"html"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/Furtsy/musechat/internal/httpx"
)

const gatewayDomainSuffix = ".metaaivm.com"

// PageFields are the server-rendered bootstrap values extracted from muse.ai.
type PageFields struct {
	GatewayURL    string
	ActiveGateway string
	VMName        string
	AuthToken     string
	NotaryToken   string
	ViewerLocale  string
}

var pageFieldPatterns = []struct {
	pattern *regexp.Regexp
	field   func(*PageFields) *string
}{
	{pageKeyPattern("gatewayUrl"), func(f *PageFields) *string { return &f.GatewayURL }},
	{pageKeyPattern("activeGatewayUrl"), func(f *PageFields) *string { return &f.ActiveGateway }},
	{pageKeyPattern("vmName"), func(f *PageFields) *string { return &f.VMName }},
	{pageKeyPattern("authToken"), func(f *PageFields) *string { return &f.AuthToken }},
	{pageKeyPattern("notaryToken"), func(f *PageFields) *string { return &f.NotaryToken }},
	{pageKeyPattern("viewerLocale"), func(f *PageFields) *string { return &f.ViewerLocale }},
}

var fallbackGatewayPattern = regexp.MustCompile(`(?i)wss://[a-z0-9-]+\.metaaivm\.com/?`)

func pageKeyPattern(key string) *regexp.Regexp {
	return regexp.MustCompile(`"` + regexp.QuoteMeta(key) + `"\s*:\s*"(([^"\\]|\\.)*)"`)
}

// ParsePageFields extracts bootstrap values from the RSC-rendered homepage.
func ParsePageFields(page string) PageFields {
	text := strings.ReplaceAll(page, `\"`, `"`)
	text = strings.ReplaceAll(text, `\/`, `/`)
	text = strings.ReplaceAll(text, `&`, `&`)
	text = html.UnescapeString(text)

	fields := PageFields{}
	for _, entry := range pageFieldPatterns {
		match := entry.pattern.FindStringSubmatch(text)
		if len(match) < 2 {
			continue
		}
		value := match[1]
		if decoded, err := strconv.Unquote(`"` + value + `"`); err == nil {
			value = decoded
		}
		*entry.field(&fields) = value
	}
	if fields.GatewayURL == "" {
		fields.GatewayURL = fallbackGatewayPattern.FindString(text)
	}
	return fields
}

// ValidGateway reports whether gateway is a wss URL on metaaivm.com. The page
// is untrusted input and the auth token is sent to this host, so anything
// else (other schemes, userinfo, ports, lookalike domains) is rejected.
func ValidGateway(gateway string) bool {
	parsed, err := url.Parse(gateway)
	if err != nil || parsed.Scheme != "wss" || parsed.User != nil || parsed.Port() != "" {
		return false
	}
	host := strings.ToLower(parsed.Hostname())
	return strings.HasSuffix(host, gatewayDomainSuffix) && len(host) > len(gatewayDomainSuffix)
}

// VMIDFromGateway returns the first hostname label, which is the VM id.
func VMIDFromGateway(gateway string) string {
	parsed, err := url.Parse(gateway)
	if err != nil {
		return ""
	}
	label, _, _ := strings.Cut(parsed.Hostname(), ".")
	return label
}

func fetchPage(ctx context.Context, client *httpx.Client) (*httpx.Response, error) {
	return client.DoContext(ctx, "GET", baseURL+"/", nil, map[string]string{
		"accept":         "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
		"sec-fetch-site": "none",
		"sec-fetch-mode": "navigate",
		"sec-fetch-dest": "document",
	}, 0)
}
