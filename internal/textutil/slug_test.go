package textutil

import (
	"strings"
	"testing"
)

func TestSlug(t *testing.T) {
	cases := map[string]string{
		"Hello, World!":            "hello-world",
		"../../etc/passwd":         "etc-passwd",
		`..\..\windows\system32`:   "windows-system32",
		"Türkçe başlık":            "türkçe-başlık",
		"日本語 のチャット":                "日本語-のチャット",
		"  --  ":                   "chat",
		"CON":                      "_con",
		"nul":                      "_nul",
		"emoji 🎉 party":            "emoji-party",
		"a\x00b\nc":                "a-b-c",
		strings.Repeat("abc ", 30): "abc-abc-abc-abc-abc-abc-abc-abc-abc-abc",
		"trailing-and-dots....":    "trailing-and-dots",
	}
	for in, want := range cases {
		got := Slug(in, "chat")
		if got != want {
			t.Errorf("Slug(%q) = %q, want %q", in, got, want)
		}
		if strings.ContainsAny(got, `/\.:`) || len([]rune(got)) > 40 {
			t.Errorf("Slug(%q) = %q is unsafe", in, got)
		}
	}
}
