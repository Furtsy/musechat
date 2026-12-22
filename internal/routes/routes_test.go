package routes

import "testing"

func TestLookupAndAliases(t *testing.T) {
	route, ok := Lookup("chat.history")
	if !ok {
		t.Fatal("chat.history missing from routes")
	}
	if route.HTTP != "GET" || route.Path == "" {
		t.Fatalf("unexpected chat.history route: %+v", route)
	}
	alias, ok := Lookup("/nodes/list")
	if !ok || alias.Method != "node.list" {
		t.Fatalf("alias /nodes/list resolved to %+v, ok=%v", alias, ok)
	}
	if _, ok := Lookup("no.such.method"); ok {
		t.Fatal("unknown method must not resolve")
	}
	all, err := All()
	if err != nil || len(all) != 457 {
		t.Fatalf("All: len=%d err=%v; route table count changed, update docs/tests deliberately", len(all), err)
	}
}

func TestExpand(t *testing.T) {
	route := Route{Method: "x", Path: "/api/saved/items/{item_id}"}
	got, err := route.Expand(map[string]string{"item_id": "a/b"})
	if err != nil {
		t.Fatal(err)
	}
	if got != "/api/saved/items/a%2Fb" {
		t.Fatalf("got %q", got)
	}
	if _, err := route.Expand(nil); err == nil {
		t.Fatal("missing parameter must fail")
	}
	wild := Route{Method: "x", Path: "/files/{*path}"}
	got, err = wild.Expand(map[string]string{"path": "workspace/a b.txt"})
	if err != nil || got != "/files/workspace/a%20b.txt" {
		t.Fatalf("wildcard got %q err=%v", got, err)
	}
	// Dots inside a name are ordinary characters, not traversal.
	if got, err = route.Expand(map[string]string{"item_id": "a..b"}); err != nil || got != "/api/saved/items/a..b" {
		t.Fatalf("dotted name got %q err=%v", got, err)
	}
	if got, err = wild.Expand(map[string]string{"path": "workspace/a..b"}); err != nil || got != "/files/workspace/a..b" {
		t.Fatalf("wildcard dotted name got %q err=%v", got, err)
	}
}

func TestExpandRejectsTraversal(t *testing.T) {
	single := Route{Method: "x", Path: "/api/saved/items/{item_id}"}
	for _, value := range []string{"..", ".", "%2e%2e", "%2E%2E", "%2e.", ".%2e", "%252e%252e", "a/../b", "a/./b", `a\..\b`, "%2f..%2f"} {
		if got, err := single.Expand(map[string]string{"item_id": value}); err == nil {
			t.Errorf("single value %q expanded to %q; want error", value, got)
		}
	}
	wild := Route{Method: "x", Path: "/files/{*path}"}
	for _, value := range []string{"..", ".", "../secret", "workspace/../../secret", "workspace/%2e%2e/secret", "workspace/%252e%252e/secret", "workspace/./file", "/../secret"} {
		if got, err := wild.Expand(map[string]string{"path": value}); err == nil {
			t.Errorf("wildcard value %q expanded to %q; want error", value, got)
		}
	}
}

func TestServiceIDs(t *testing.T) {
	cases := map[string]uint64{"": 0, "daemon": 0, "sentinel": 1, "vault": 2, "authd": 3, "ssh_access": 4, "yolk": 5}
	for name, want := range cases {
		if got := (Route{Service: name}).ServiceID(); got != want {
			t.Errorf("ServiceID(%q) = %d, want %d", name, got, want)
		}
	}
}
