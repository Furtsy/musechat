package openaiserver

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestDecodeBodyRejectsTrailingData(t *testing.T) {
	var v struct{ A int }
	if err := decodeBody(strings.NewReader(` {"A":1} `+"\n"), &v); err != nil || v.A != 1 {
		t.Fatalf("valid body: %v, %+v", err, v)
	}
	if err := decodeBody(strings.NewReader(`{"A":1}{"A":2}`), &v); err == nil {
		t.Fatal("second JSON value must be rejected")
	}
	if err := decodeBody(strings.NewReader(`{"A":1} garbage`), &v); err == nil {
		t.Fatal("trailing garbage must be rejected")
	}
}

func TestDecodeBodyKeepsTooLargeError(t *testing.T) {
	var v struct{ A string }
	body := http.MaxBytesReader(nil, io.NopCloser(strings.NewReader(`{"A":"`+strings.Repeat("x", 64)+`"}`+strings.Repeat(" ", 64))), 32)
	err := decodeBody(body, &v)
	var tooBig *http.MaxBytesError
	if !errors.As(err, &tooBig) {
		t.Fatalf("want MaxBytesError, got %v", err)
	}
}
