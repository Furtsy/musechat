package cli

import (
	"strings"
	"testing"
)

func TestSuggestCommand(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"chta", "chat"},
		{"hsitory", "history"},
		{"exprot", "export"},
		{"doctr", "doctor"},
		{"SERVE", "serve"},
		{"comit", "commit"},
		{"frobnicate", ""},
		{"x", ""},
		{"", ""},
	} {
		if got := suggestCommand(tc.in); got != tc.want {
			t.Errorf("suggestCommand(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestEditDistance(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want int
	}{
		{"", "", 0},
		{"chat", "chat", 0},
		{"chta", "chat", 1},
		{"chat", "chats", 1},
		{"kitten", "sitting", 3},
		{"", "abc", 3},
	} {
		if got := editDistance(tc.a, tc.b); got != tc.want {
			t.Errorf("editDistance(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestUnknownCommandSuggests(t *testing.T) {
	code, err := runCommand("chta", nil, flags{}, painter{}, func(string, string) {})
	if code != exitUsage || err == nil || !strings.Contains(err.Error(), "Did you mean `musechat chat`?") {
		t.Fatalf("code %d err %v", code, err)
	}
}
