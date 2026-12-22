package openaiserver

import (
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// metricPaths is the fixed set of labels /metrics may emit. Anything else is
// folded into "other" so a scanner cannot grow the map without bound.
var metricPaths = map[string]bool{
	"/healthz":                  true,
	"/metrics":                  true,
	"/v1/models":                true,
	"/v1/models/{id}":           true,
	"/v1/chat/completions":      true,
	"/v1/messages":              true,
	"/v1/messages/count_tokens": true,
	"/v1/responses":             true,
	"/":                         true,
}

type metricKey struct {
	path   string
	status string
}

type metrics struct {
	mu       sync.Mutex
	requests map[metricKey]uint64
	duration time.Duration
	count    uint64
}

func newMetrics() *metrics {
	return &metrics{requests: map[metricKey]uint64{}}
}

func (m *metrics) observe(path string, status int, elapsed time.Duration) {
	path = metricPath(path)
	m.mu.Lock()
	m.requests[metricKey{path: path, status: strconv.Itoa(status)}]++
	m.duration += elapsed
	m.count++
	m.mu.Unlock()
}

func metricPath(path string) string {
	if metricPaths[path] {
		return path
	}
	if id, ok := strings.CutPrefix(path, "/v1/models/"); ok && id != "" && !strings.Contains(id, "/") {
		return "/v1/models/{id}"
	}
	return "other"
}

func (m *metrics) write(w http.ResponseWriter) {
	m.mu.Lock()
	keys := make([]metricKey, 0, len(m.requests))
	for key := range m.requests {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].path != keys[j].path {
			return keys[i].path < keys[j].path
		}
		return keys[i].status < keys[j].status
	})
	requests := make(map[metricKey]uint64, len(m.requests))
	for key, value := range m.requests {
		requests[key] = value
	}
	duration, count := m.duration, m.count
	m.mu.Unlock()

	var out strings.Builder
	out.WriteString("# HELP musechat_http_requests_total HTTP requests by endpoint and status.\n")
	out.WriteString("# TYPE musechat_http_requests_total counter\n")
	for _, key := range keys {
		_, _ = fmt.Fprintf(&out, "musechat_http_requests_total{path=%q,status=%q} %d\n", key.path, key.status, requests[key])
	}
	out.WriteString("# HELP musechat_http_request_duration_seconds Sum of request durations.\n")
	out.WriteString("# TYPE musechat_http_request_duration_seconds summary\n")
	_, _ = fmt.Fprintf(&out, "musechat_http_request_duration_seconds_sum %g\n", duration.Seconds())
	_, _ = fmt.Fprintf(&out, "musechat_http_request_duration_seconds_count %d\n", count)
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(out.String()))
}

// statusWriter remembers the status while keeping ResponseController's
// unwrapping (SSE flushing) intact.
type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *statusWriter) Write(data []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(data)
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// instrument records metrics and optionally logs one line per request. It
// never sees request or reply bodies.
func (s *server) instrument(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w}
		next.ServeHTTP(sw, r)
		if sw.status == 0 {
			sw.status = http.StatusOK
		}
		elapsed := time.Since(start)
		s.metrics.observe(r.URL.Path, sw.status, elapsed)
		if s.cfg.LogRequests != nil {
			s.cfg.LogRequests(r.Method, r.URL.Path, sw.status, elapsed)
		}
	})
}
