package chat

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Furtsy/musechat/internal/hatch"
	"github.com/Furtsy/musechat/internal/state"
)

func TestIsHTTPFailure(t *testing.T) {
	if isHTTPFailure(errors.New("plain")) {
		t.Fatal("plain error classified as HTTP failure")
	}
	if isHTTPFailure(&hatch.HTTPError{Status: http.StatusBadRequest - 1}) {
		t.Fatal("3xx classified as HTTP failure")
	}
	if !isHTTPFailure(&hatch.HTTPError{Status: http.StatusBadRequest}) {
		t.Fatal("400 not classified as HTTP failure")
	}
	if !isHTTPFailure(fmt.Errorf("wrapped: %w", &hatch.HTTPError{Status: http.StatusInternalServerError})) {
		t.Fatal("wrapped 500 not classified as HTTP failure")
	}
}

func TestIsAuthFailure(t *testing.T) {
	if isAuthFailure(errors.New("plain")) {
		t.Fatal("plain error classified as auth failure")
	}
	if isAuthFailure(&hatch.HTTPError{Status: http.StatusBadRequest}) {
		t.Fatal("400 classified as auth failure")
	}
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		if !isAuthFailure(&hatch.HTTPError{Status: status}) {
			t.Fatalf("%d not classified as auth failure", status)
		}
	}
}

func TestAckStatusError(t *testing.T) {
	if ackStatusError(nil) != nil {
		t.Fatal("nil response returned an error")
	}
	if ackStatusError(&hatch.Response{Status: http.StatusNoContent}) != nil {
		t.Fatal("204 response returned an error")
	}

	err := ackStatusError(&hatch.Response{Status: http.StatusBadRequest, Text: "bad request"})
	var httpErr *hatch.HTTPError
	if !errors.As(err, &httpErr) {
		t.Fatalf("error = %v, want *hatch.HTTPError", err)
	}
	if httpErr.Status != http.StatusBadRequest || httpErr.Detail != "bad request" {
		t.Fatalf("HTTPError = %#v", httpErr)
	}

	long := strings.Repeat("x", errorDetailLimit+10)
	err = ackStatusError(&hatch.Response{Status: http.StatusInternalServerError, Text: long})
	if !errors.As(err, &httpErr) || len([]rune(httpErr.Detail)) != errorDetailLimit {
		t.Fatalf("truncated detail = %q", httpErr.Detail)
	}
}

func TestTimezone(t *testing.T) {
	t.Setenv("TZ", "Europe/Istanbul")
	if got := timezone(); got != "Europe/Istanbul" {
		t.Fatalf("timezone() = %q", got)
	}
}

func TestClamp(t *testing.T) {
	low, high := 10*time.Second, 20*time.Second
	if got := clamp(5*time.Second, low, high); got != low {
		t.Fatalf("clamp below = %s", got)
	}
	if got := clamp(25*time.Second, low, high); got != high {
		t.Fatalf("clamp above = %s", got)
	}
	if got := clamp(15*time.Second, low, high); got != 15*time.Second {
		t.Fatalf("clamp inside = %s", got)
	}
}

func TestFirstN(t *testing.T) {
	cases := []struct {
		text string
		n    int
		want string
	}{
		{"abcdef", 3, "abc"},
		{"abcdef", 10, "abcdef"},
		{"abcdef", 0, ""},
		{"a😀b", 2, "a😀"},
	}
	for _, tc := range cases {
		if got := firstN(tc.text, tc.n); got != tc.want {
			t.Fatalf("firstN(%q, %d) = %q, want %q", tc.text, tc.n, got, tc.want)
		}
	}
}

func TestHistoryPath(t *testing.T) {
	got := historyPath(25, "a b&c")
	want := "/chat/history?limit=25&session_id=a+b%26c"
	if got != want {
		t.Fatalf("historyPath = %q, want %q", got, want)
	}
}

func TestTouchSessionTitleStaysValidUTF8AndOneLine(t *testing.T) {
	st := state.Empty()
	s := &Service{State: &st}
	prompt := strings.Repeat("ş", 50) + "\nikinci satır"
	s.TouchSession("chat-1", prompt)
	title := st.Sessions[0].Title
	if !utf8.ValidString(title) || len(title) > maxTitleBytes || strings.ContainsAny(title, "\n\r") {
		t.Fatalf("title %q (%d bytes, valid %v)", title, len(title), utf8.ValidString(title))
	}
	s.TouchSession("chat-2", "  first line\n\nsecond  ")
	if got := st.Sessions[0].Title; got != "first line second" {
		t.Fatalf("title %q", got)
	}
}
