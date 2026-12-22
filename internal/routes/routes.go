// Package routes describes the known Muse gateway methods.
//
// The method table is derived from the public Muse web client and vendored
// from nikships/muse-cli (MIT; see LICENSES/nikships-muse-cli.txt at the repo root).
package routes

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
)

//go:embed routes.json
var embedded []byte

// Route is one gateway method.
type Route struct {
	Method           string   `json:"method"`
	HTTP             string   `json:"http"`
	Path             string   `json:"path"`
	Service          string   `json:"service"`
	Aliases          []string `json:"aliases"`
	RequestBody      string   `json:"requestBody"`
	ResponseType     string   `json:"responseType"`
	NoiseOnly        bool     `json:"noiseOnly"`
	Channel          string   `json:"channel"`
	MaxResponseBytes int      `json:"maxResponseBytes"`
	RequestTimeoutMs int      `json:"requestTimeoutMs"`
}

var (
	loadOnce sync.Once
	loaded   []Route
	loadedBy map[string]int
	loadErr  error
)

func load() {
	loadOnce.Do(func() {
		if err := json.Unmarshal(embedded, &loaded); err != nil {
			loadErr = fmt.Errorf("routes: %w", err)
			return
		}
		loadedBy = make(map[string]int, len(loaded)*2)
		for i, route := range loaded {
			for _, key := range append([]string{route.Method}, route.Aliases...) {
				key = strings.ToLower(strings.TrimSpace(key))
				if key == "" {
					continue
				}
				if _, exists := loadedBy[key]; !exists {
					loadedBy[key] = i
				}
			}
		}
	})
}

// All returns the known routes sorted by method name.
func All() ([]Route, error) {
	load()
	if loadErr != nil {
		return nil, loadErr
	}
	out := append([]Route(nil), loaded...)
	sort.Slice(out, func(i, j int) bool { return out[i].Method < out[j].Method })
	return out, nil
}

// Lookup resolves a method name or alias.
func Lookup(method string) (Route, bool) {
	load()
	if loadErr != nil {
		return Route{}, false
	}
	i, ok := loadedBy[strings.ToLower(strings.TrimSpace(method))]
	if !ok {
		return Route{}, false
	}
	return loaded[i], true
}

// ServiceID maps a route service name to its gateway service id.
func (r Route) ServiceID() uint64 {
	switch strings.ToLower(r.Service) {
	case "sentinel":
		return 1
	case "vault":
		return 2
	case "authd":
		return 3
	case "ssh_access":
		return 4
	case "yolk":
		return 5
	default:
		return 0
	}
}

var pathParam = regexp.MustCompile(`\{(\*?)([^{}]+)\}`)

// containsDotSegment reports whether value, any percent-decoded form of it, or
// any of its slash/backslash-separated segments is "." or "..". This catches
// traversal such as "..", "%2e%2e" and "a/%2e%2e/b" before expansion.
func containsDotSegment(value string) bool {
	const maxDecodeDepth = 4
	current := value
	for depth := 0; depth <= maxDecodeDepth; depth++ {
		for _, segment := range strings.Split(strings.ReplaceAll(current, `\`, "/"), "/") {
			if segment == "." || segment == ".." {
				return true
			}
		}
		decoded, err := url.PathUnescape(current)
		if err != nil || decoded == current {
			break
		}
		current = decoded
	}
	return false
}

// Expand fills path placeholders from params and rejects missing values or
// values that would introduce dot path segments (path traversal).
func (r Route) Expand(params map[string]string) (string, error) {
	var missing []string
	expanded := pathParam.ReplaceAllStringFunc(r.Path, func(match string) string {
		parts := pathParam.FindStringSubmatch(match)
		wildcard, key := parts[1] == "*", parts[2]
		value, ok := params[key]
		if !ok {
			missing = append(missing, key)
			return match
		}
		if wildcard {
			value = strings.TrimPrefix(value, "/")
			segments := strings.Split(value, "/")
			for i, segment := range segments {
				segments[i] = url.PathEscape(segment)
			}
			return strings.Join(segments, "/")
		}
		return url.PathEscape(value)
	})
	if len(missing) > 0 {
		sort.Strings(missing)
		return "", fmt.Errorf("missing path parameter(s) for %s: %s (use --param name=value)", r.Method, strings.Join(missing, ", "))
	}
	for _, match := range pathParam.FindAllStringSubmatch(r.Path, -1) {
		key := match[2]
		if value, ok := params[key]; ok && containsDotSegment(value) {
			return "", fmt.Errorf("path parameter %q for %s contains a dot path segment (., .. or an encoded form)", key, r.Method)
		}
	}
	if containsDotSegment(expanded) {
		return "", fmt.Errorf("expanded path for %s contains a dot path segment", r.Method)
	}
	return expanded, nil
}
