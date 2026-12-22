package cli

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Furtsy/musechat/internal/state"
)

func TestGrowth(t *testing.T) {
	cases := []struct {
		sent, full, want string
		ok               bool
	}{
		{"", "Hel", "Hel", true},
		{"Hel", "Hello", "lo", true},
		{"Hello", "Hello", "", false},
		{"Hello", "Help", "", false},
	}
	for _, c := range cases {
		got, ok := growth(c.sent, c.full)
		if got != c.want || ok != c.ok {
			t.Errorf("growth(%q,%q) = %q,%v", c.sent, c.full, got, ok)
		}
	}
}

func TestServeStatus(t *testing.T) {
	if status, _ := serveStatus(errors.New("x")); status != http.StatusBadGateway {
		t.Fatalf("runtime: %d", status)
	}
	if status, kind := serveStatus(context.Canceled); status != http.StatusBadGateway || kind != kindInterrupted {
		t.Fatalf("canceled: %d %s", status, kind)
	}
}

func TestServeRefusesNonLoopback(t *testing.T) {
	f := flags{values: map[string]string{"addr": "0.0.0.0:11435"}, bools: map[string]bool{}}
	err := serveCommand(nil, f, func(string, string) {})
	if code, _ := classify(err); code != exitUsage {
		t.Fatalf("want usage error, got %v", err)
	}
}

func TestServeKey(t *testing.T) {
	t.Setenv(APIKeyEnv, "")
	given := flags{values: map[string]string{"api-key": "mine"}, bools: map[string]bool{}}
	if key, gen, _ := resolveAPIKey(given); key != "mine" || gen {
		t.Fatal("given key must be kept")
	}
	empty := flags{values: map[string]string{}, bools: map[string]bool{}}
	if key, gen, _ := resolveAPIKey(empty); len(key) != 48 || !gen {
		t.Fatal("generated key must be 48 hex chars")
	}
}

func TestServeRequestLoggerWritesJSONWithoutBodies(t *testing.T) {
	out := captureStderr(t, func() {
		serveRequestLogger(true)("POST", "/v1/responses", 429, 12*time.Millisecond)
	})
	var row map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &row); err != nil {
		t.Fatalf("log line is not JSON: %q", out)
	}
	if row["event"] != "request" || row["method"] != "POST" || row["path"] != "/v1/responses" || row["status"] != float64(429) {
		t.Fatalf("row = %+v", row)
	}
	for _, forbidden := range []string{"prompt", "reply", "body"} {
		if strings.Contains(out, forbidden) {
			t.Fatalf("log leaked %q: %s", forbidden, out)
		}
	}
	if serveRequestLogger(false) != nil {
		t.Fatal("disabled logger must be nil")
	}
}

func TestServeRotatingRejectsFewAccountsAndBadTimeout(t *testing.T) {
	t.Run("few accounts", func(t *testing.T) {
		t.Setenv("MUSE_STATE_DIR", t.TempDir())

		err := serveRotating(
			nil,
			flags{values: map[string]string{}, bools: map[string]bool{}},
			func(string, string) {},
			"test-key", false, false, time.Second, nil,
		)
		if err == nil || !strings.Contains(err.Error(), "at least two saved accounts") {
			t.Fatalf("serveRotating error = %v", err)
		}
	})

	t.Run("bad timeout", func(t *testing.T) {
		saveServeAccountsForTest(t, "Work", "Personal")
		ln := listenLoopback(t)

		err := serveRotating(
			ln,
			flags{values: map[string]string{"timeout": "0"}, bools: map[string]bool{}},
			func(string, string) {},
			"test-key", false, false, time.Second, nil,
		)
		if err == nil || !strings.Contains(err.Error(), "--timeout") {
			t.Fatalf("serveRotating error = %v, want --timeout validation", err)
		}
	})
}

func TestServeCommandRejectsBadInputsBeforeServing(t *testing.T) {
	st := &state.State{Cookies: map[string]string{}}
	t.Setenv(APIKeyEnv, "")

	t.Run("bad queue wait", func(t *testing.T) {
		err := serveCommand(
			st,
			flags{values: map[string]string{"queue-wait": "0"}, bools: map[string]bool{}},
			func(string, string) {},
		)
		if err == nil || !strings.Contains(err.Error(), "--queue-wait") {
			t.Fatalf("serveCommand error = %v, want --queue-wait validation", err)
		}
	})

	t.Run("missing API key file", func(t *testing.T) {
		err := serveCommand(
			st,
			flags{
				values: map[string]string{
					"addr":         "127.0.0.1:0",
					"api-key-file": t.TempDir() + "/missing.key",
				},
				bools: map[string]bool{},
			},
			func(string, string) {},
		)
		if err == nil || !strings.Contains(err.Error(), "cannot read API key file") {
			t.Fatalf("serveCommand error = %v, want API key file error", err)
		}
	})

	t.Run("address already in use", func(t *testing.T) {
		ln := listenLoopback(t)
		err := serveCommand(
			st,
			flags{
				values: map[string]string{
					"addr":    ln.Addr().String(),
					"api-key": "0123456789abcdef", //gitleaks:allow
				},
				bools: map[string]bool{},
			},
			func(string, string) {},
		)
		if err == nil || !strings.Contains(err.Error(), "cannot listen on") {
			t.Fatalf("serveCommand error = %v, want listen failure", err)
		}
	})
}
