package id

import (
	"regexp"
	"strings"
	"testing"
)

var uuidV4 = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func TestNewIsUUIDv4(t *testing.T) {
	seen := map[string]bool{}
	for range 100 {
		got := New()
		if !uuidV4.MatchString(got) {
			t.Fatalf("New() = %q is not a UUID v4", got)
		}
		if seen[got] {
			t.Fatalf("duplicate UUID %q", got)
		}
		seen[got] = true
	}
}

func TestSafe(t *testing.T) {
	for _, ok := range []string{New(), "session-1", "s1", "a.b_c:d", strings.Repeat("a", 128)} {
		if !Safe(ok) {
			t.Errorf("Safe(%q) = false", ok)
		}
	}
	for _, bad := range []string{"", "$(calc)", "`id`", "a b", "a;b", "a\nb", "-rf", "../x", "a\x1b[31m", "a*", "é", strings.Repeat("a", 129)} {
		if Safe(bad) {
			t.Errorf("Safe(%q) = true", bad)
		}
	}
}
