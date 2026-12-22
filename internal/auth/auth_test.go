package auth

import (
	"strings"
	"testing"

	"github.com/Furtsy/musechat/internal/httpx"
)

func TestParseCookieJSONMap(t *testing.T) {
	got, err := ParseCookieInput(`{"hatch_sess":"abc","other":"1"}`)
	if err != nil {
		t.Fatal(err)
	}
	if got["hatch_sess"] != "abc" || got["other"] != "1" {
		t.Fatalf("cookies = %#v", got)
	}
}

func TestParseCookieStorageStateFiltersDomains(t *testing.T) {
	got, err := ParseCookieInput(`{"cookies":[
		{"name":"hatch_sess","value":"abc","domain":".muse.ai"},
		{"name":"unrelated","value":"x","domain":".example.com"}
	]}`)
	if err != nil {
		t.Fatal(err)
	}
	if got["hatch_sess"] != "abc" {
		t.Fatalf("hatch_sess = %q", got["hatch_sess"])
	}
	if _, ok := got["unrelated"]; ok {
		t.Fatal("cookie from an unrelated domain was imported")
	}
}

func TestParseCookieNetscapeHttpOnly(t *testing.T) {
	input := "# Netscape HTTP Cookie File\n#HttpOnly_.muse.ai\tTRUE\t/\tTRUE\t0\thatch_sess\thttp-only-value\n"
	got, err := ParseCookieInput(input)
	if err != nil {
		t.Fatal(err)
	}
	if got["hatch_sess"] != "http-only-value" {
		t.Fatalf("cookies = %#v", got)
	}
}

func TestParseCookieHeaderAndBareToken(t *testing.T) {
	got, err := ParseCookieInput("hatch_sess=abc; theme=dark")
	if err != nil {
		t.Fatal(err)
	}
	if got["hatch_sess"] != "abc" || got["theme"] != "dark" {
		t.Fatalf("cookies = %#v", got)
	}
	got, err = ParseCookieInput("abcdefghijklmnopqrstuvwxyz")
	if err != nil {
		t.Fatal(err)
	}
	if got["hatch_sess"] != "abcdefghijklmnopqrstuvwxyz" {
		t.Fatalf("bare token = %#v", got)
	}
}

func TestMaskContact(t *testing.T) {
	if got := MaskContact("alice@example.com"); got != "a***@example.com" {
		t.Fatalf("email mask = %q", got)
	}
	if got := MaskContact("+15551234567"); got != "***67" {
		t.Fatalf("phone mask = %q", got)
	}
	for _, input := range []string{"a@b.co", "ğ@örnek.tr", "şşşşş", "ççççç"} {
		_ = MaskContact(input)
	}
	if got := MaskContact("ççççç"); got != "***çç" {
		t.Fatalf("unicode mask = %q", got)
	}
}

func TestErrorFromRedactsBeforeTruncating(t *testing.T) {
	text := strings.Repeat("x", 190) + " alice@example.com"
	err := errorFrom(&httpx.Response{Status: 400, Text: text}, "failed")
	if strings.Contains(err.Error(), "alice") || strings.Contains(err.Error(), "@") {
		t.Fatalf("email leaked: %q", err)
	}
	if !strings.HasSuffix(err.Error(), "[email]") {
		t.Fatalf("unexpected detail: %q", err)
	}
}

func TestErrorFromTruncatesOnRuneBoundary(t *testing.T) {
	err := errorFrom(&httpx.Response{Status: 500, Text: strings.Repeat("ç", 500)}, "failed")
	detail := strings.TrimPrefix(err.Error(), "failed: ")
	if len([]rune(detail)) != maxErrorDetailRunes || strings.ContainsRune(detail, '\uFFFD') {
		t.Fatalf("bad truncation: %d runes", len([]rune(detail)))
	}
}

func TestErrorFromFallsBackToStatus(t *testing.T) {
	err := errorFrom(&httpx.Response{Status: 502}, "failed")
	if err.Error() != "failed: HTTP 502" {
		t.Fatalf("err = %q", err)
	}
}

func TestPickResultFallsBackToNestedResult(t *testing.T) {
	data := map[string]any{"result": map[string]any{"viewer_id": "v1"}}
	if got := pickResult(data, "viewer_id"); got != "v1" {
		t.Fatalf("nested = %q", got)
	}
	if got := pickResult(map[string]any{"viewer_id": "top"}, "viewer_id"); got != "top" {
		t.Fatalf("top = %q", got)
	}
	if got := pickResult(nil, "viewer_id"); got != "" {
		t.Fatalf("nil = %q", got)
	}
}

func TestParseCookieJSONArray(t *testing.T) {
	got, err := ParseCookieInput(`[{"name":"a","value":{"value":"1"},"domain":"muse.ai"},{"name":"b","value":"2","domain":"x.com"}]`)
	if err != nil || got["a"] != "1" || len(got) != 1 {
		t.Fatalf("cookies = %#v err = %v", got, err)
	}
}

func TestParseCookieRejectsGarbage(t *testing.T) {
	if _, err := ParseCookieInput("not a cookie!"); err == nil {
		t.Fatal("garbage was accepted")
	}
	if _, err := ParseCookieInput("{broken"); err == nil {
		t.Fatal("broken JSON was accepted")
	}
}

func TestParseCookieInputAcceptsCopiedRequestHeader(t *testing.T) {
	for _, input := range []string{
		"Cookie: hatch_sess=abc123; other=x",
		"cookie: hatch_sess=abc123; other=x",
		"COOKIE:hatch_sess=abc123",
	} {
		got, err := ParseCookieInput(input)
		if err != nil || got["hatch_sess"] != "abc123" {
			t.Errorf("%q: got %v, %v", input, got, err)
		}
		for name := range got {
			if strings.Contains(strings.ToLower(name), "cookie") {
				t.Errorf("%q: header name kept as cookie %q", input, name)
			}
		}
	}
}
