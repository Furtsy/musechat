package openaiserver

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
)

const keyBytes = 24

// NewKey returns a random API key (24 bytes, hex encoded).
func NewKey() (string, error) {
	buf := make([]byte, keyBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("cannot generate API key: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

// CheckBind refuses any listen address that is not loopback unless insecure.
// Host names other than "localhost" are refused too: they may resolve to a
// public interface.
func CheckBind(addr string, insecure bool) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("invalid address %q: %w", addr, err)
	}
	if insecure || host == "localhost" {
		return nil
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return nil
	}
	return errors.New("refusing to listen on a non-loopback address; use 127.0.0.1 or pass --insecure-bind-any")
}

// keyMatches compares digests so neither the length nor the content of the
// key leaks through timing.
func keyMatches(header, key string) bool {
	token, ok := strings.CutPrefix(header, "Bearer ")
	ok = ok && key != ""
	if !ok {
		return false
	}
	got, want := sha256.Sum256([]byte(token)), sha256.Sum256([]byte(key))
	return subtle.ConstantTimeCompare(got[:], want[:]) == 1
}

func (s *server) authed(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		header := r.Header.Get("Authorization")
		if k := r.Header.Get("X-Api-Key"); k != "" && header == "" {
			header = "Bearer " + k // Anthropic SDKs send the key this way
		}
		if !keyMatches(header, s.cfg.APIKey) {
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeRouteError(w, r, http.StatusUnauthorized, "authentication_error", "invalid_api_key", "Invalid or missing API key.")
			return
		}
		next(w, r)
	}
}

// guardLoopback blocks DNS-rebinding and cross-site browser requests: a page
// on another origin can reach a loopback listener, so the Host and Origin the
// browser sends must both be loopback. Non-browser clients send no Origin.
func (s *server) guardLoopback(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.cfg.AllowAnyHost && !loopbackHost(r.Host) {
			writeRouteError(w, r, http.StatusForbidden, "invalid_request_error", "forbidden_host", "Host header is not loopback.")
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" && !loopbackOrigin(origin) {
			writeRouteError(w, r, http.StatusForbidden, "invalid_request_error", "forbidden_origin", "Cross-origin requests are not allowed.")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func loopbackOrigin(origin string) bool {
	u, err := url.Parse(origin)
	return err == nil && u.Host != "" && loopbackHost(u.Host)
}

// loopbackHost accepts localhost and loopback IPs with or without a port.
func loopbackHost(hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
