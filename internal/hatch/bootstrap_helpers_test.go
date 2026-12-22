package hatch

import (
	"net/url"
	"reflect"
	"strings"
	"testing"
)

func TestBuildWSURLEscapesAndOmitsEmptyNotary(t *testing.T) {
	raw := buildWSURL("vm 1&x", "tok/en=", "")
	if !strings.HasPrefix(raw, defaultWSHost+"?") {
		t.Fatalf("url %q does not start with %q", raw, defaultWSHost)
	}
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if q.Get("vm_id") != "vm 1&x" || q.Get("auth_token") != "tok/en=" || q.Get("app_id") != appID {
		t.Fatalf("query was not escaped round-trip: %v", q)
	}
	if q.Get("request_id") == "" {
		t.Fatal("request_id missing")
	}
	if q.Has("notary_token") {
		t.Fatal("empty notary token must be omitted")
	}
	if !strings.Contains(buildWSURL("v", "t", "n 1"), "notary_token=n+1") {
		t.Fatal("notary token not added")
	}
}

func TestCopyCookiesIsIndependent(t *testing.T) {
	in := map[string]string{"a": "1"}
	out := copyCookies(in)
	out["a"] = "2"
	out["b"] = "3"
	if in["a"] != "1" || len(in) != 1 {
		t.Fatalf("input was mutated: %v", in)
	}
	if got := copyCookies(nil); got == nil || len(got) != 0 {
		t.Fatalf("nil input should give an empty map, got %#v", got)
	}
}

func TestMapOfAndPickString(t *testing.T) {
	if mapOf("nope") != nil || mapOf(nil) != nil {
		t.Fatal("non-map must give nil")
	}
	m := map[string]any{"x": ""}
	if !reflect.DeepEqual(mapOf(m), m) {
		t.Fatal("map must pass through")
	}
	fields := map[string]any{"a": "", "b": 7, "c": "found", "d": "later"}
	if got := pickString(fields, "a", "b", "c", "d"); got != "found" {
		t.Fatalf("pickString = %q, want first non-empty string", got)
	}
	if got := pickString(fields, "a", "b", "missing"); got != "" {
		t.Fatalf("pickString = %q, want empty", got)
	}
}
