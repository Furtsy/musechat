package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Furtsy/musechat/internal/routes"
)

func TestParseRepeatedValueFlags(t *testing.T) {
	f, err := parseArgs([]string{"raw", "chat.history", "--param", "a=1", "--param=b=2", "--query", "limit=5", "--query", "q=x"})
	if err != nil {
		t.Fatalf("parseArgs: %v", err)
	}
	if got := f.allValues("param"); len(got) != 2 || got[0] != "a=1" || got[1] != "b=2" {
		t.Fatalf("params = %#v", got)
	}
	if got := f.allValues("query"); len(got) != 2 || got[0] != "limit=5" || got[1] != "q=x" {
		t.Fatalf("queries = %#v", got)
	}
	if f.value("query") != "q=x" {
		t.Fatalf("last value = %q", f.value("query"))
	}
}

func TestBuildRawRequest(t *testing.T) {
	route := routes.Route{Method: "saved.item_delete", HTTP: "DELETE", Path: "/api/saved/items/{item_id}"}
	f := flags{
		values: map[string]string{"body": "", "timeout": "5"},
		multi:  map[string][]string{"param": {"item_id=a b"}, "query": {"force=true", "tag=1", "tag=2"}},
	}
	req, err := buildRawRequest(route, f, strings.NewReader(""))
	if err != nil {
		t.Fatalf("buildRawRequest: %v", err)
	}
	if req.path != "/api/saved/items/a%20b?force=true&tag=1&tag=2" {
		t.Fatalf("path = %q", req.path)
	}
	if req.timeout != 5*time.Second {
		t.Fatalf("timeout = %v", req.timeout)
	}
}

func TestBuildRawRequestBodyFileAndErrors(t *testing.T) {
	route := routes.Route{Method: "chat.history", HTTP: "POST", Path: "/api/chat/history"}
	dir := t.TempDir()
	bodyFile := filepath.Join(dir, "body.json")
	if err := os.WriteFile(bodyFile, []byte(`{"limit":3}`), 0o600); err != nil {
		t.Fatal(err)
	}
	f := flags{values: map[string]string{"body": "@" + bodyFile}}
	req, err := buildRawRequest(route, f, nil)
	if err != nil {
		t.Fatalf("body file: %v", err)
	}
	if req.body == nil {
		t.Fatal("body was not attached")
	}
	f = flags{values: map[string]string{"body": "not json"}}
	if _, err := buildRawRequest(route, f, nil); err == nil {
		t.Fatal("invalid JSON body should fail")
	}
	f = flags{values: map[string]string{"body": `{}`}}
	empty := routes.Route{Method: "chat.mark_seen", Path: "/api/chat", RequestBody: "empty"}
	if _, err := buildRawRequest(empty, f, nil); err == nil {
		t.Fatal("body on empty-body route should fail")
	}
}

func TestListRawRoutesDoesNotFail(t *testing.T) {
	if err := listRawRoutes(flags{}); err != nil {
		t.Fatalf("listRawRoutes: %v", err)
	}
}

func TestRawErrorDetailTruncatesUTF8Safely(t *testing.T) {
	// Each rune is 2-3 bytes; a byte cut at 500 would split a rune.
	body := []byte(strings.Repeat("ş", 499) + "ğ" + "extra")
	detail := rawErrorDetail(body)
	if !utf8.ValidString(detail) {
		t.Fatalf("truncated detail is not valid UTF-8: %q", detail)
	}
	if got := utf8.RuneCountInString(detail); got != 501 { // 500 runes + ellipsis
		t.Fatalf("rune count = %d, want 501", got)
	}
	if !strings.HasSuffix(detail, "…") || !strings.HasPrefix(detail, strings.Repeat("ş", 499)+"ğ") {
		t.Fatalf("unexpected truncation: %q", detail)
	}
	short := rawErrorDetail([]byte("  kısa hata \n"))
	if short != "kısa hata" {
		t.Fatalf("short detail = %q", short)
	}
}

func TestWriteRawResponseRefusesBinaryOnStdout(t *testing.T) {
	for _, body := range [][]byte{
		{0x89, 'P', 'N', 'G', 0x00, 0x01},
		{0xff, 0xfe, 0xfd},
	} {
		var out bytes.Buffer
		err := writeRawResponse(body, "", &out, true)
		if err == nil || !strings.Contains(err.Error(), "--out") {
			t.Fatalf("binary body %v: err = %v, want --out hint", body, err)
		}
		if out.Len() != 0 {
			t.Fatalf("binary body wrote %q to stdout", out.String())
		}
	}
	// --out accepts binary and writes it unchanged.
	dir := t.TempDir()
	target := filepath.Join(dir, "response.bin")
	binary := []byte{0x89, 'P', 'N', 'G', 0x00, 0x01}
	if err := writeRawResponse(binary, target, &bytes.Buffer{}, true); err != nil {
		t.Fatalf("write to --out: %v", err)
	}
	got, err := os.ReadFile(target)
	if err != nil || !bytes.Equal(got, binary) {
		t.Fatalf("saved binary = %v err=%v", got, err)
	}
	// Text gets a trailing newline when missing.
	var out bytes.Buffer
	if err := writeRawResponse([]byte("ok"), "", &out, false); err != nil {
		t.Fatalf("text stdout: %v", err)
	}
	if out.String() != "ok\n" {
		t.Fatalf("text stdout = %q", out.String())
	}
}

func TestBuildRawRequestRejectsTraversalParam(t *testing.T) {
	route := routes.Route{Method: "saved.item_delete", HTTP: "DELETE", Path: "/api/saved/items/{item_id}"}
	for _, value := range []string{"..", ".", "%2e%2e", "a/../b"} {
		f := flags{values: map[string]string{"timeout": "5"}, multi: map[string][]string{"param": {"item_id=" + value}}}
		if req, err := buildRawRequest(route, f, nil); err == nil {
			t.Fatalf("param %q expanded to %q; want error", value, req.path)
		}
	}
}
