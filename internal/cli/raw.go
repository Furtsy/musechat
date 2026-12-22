package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Furtsy/musechat/internal/chat"
	"github.com/Furtsy/musechat/internal/hatch"
	"github.com/Furtsy/musechat/internal/routes"
	"github.com/Furtsy/musechat/internal/state"
	"github.com/Furtsy/musechat/internal/textutil"
)

// rawCommand calls a known Muse gateway method directly over the encrypted
// connection. It is the escape hatch for features musechat does not wrap.
func rawCommand(st *state.State, f flags, rest []string, log func(string, string)) error {
	if f.has("list") {
		return listRawRoutes(f)
	}
	if len(rest) == 0 {
		return usagef("usage: musechat raw <method> [--param k=v] [--query k=v] [--body JSON|@file|-]")
	}
	if len(rest) > 1 {
		return usagef("raw takes one method name; quote JSON arguments or pass --body/--param")
	}
	route, ok := routes.Lookup(rest[0])
	if !ok {
		return usagef("unknown gateway method %q; run `musechat raw --list`", rest[0])
	}
	req, err := buildRawRequest(route, f, os.Stdin)
	if err != nil {
		return err
	}
	return withConnection(st, f, log, func(client *hatch.Client, _ *chat.Service) error {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		response, err := client.RequestContext(ctx, route.HTTP, req.path, req.body, nil, route.ServiceID(), req.timeout)
		if err != nil {
			return err
		}
		if response.Status < 200 || response.Status >= 300 {
			detail := rawErrorDetail(response.Body)
			if detail == "" {
				return fmt.Errorf("%s failed with HTTP %d", route.Method, response.Status)
			}
			return fmt.Errorf("%s failed with HTTP %d: %s", route.Method, response.Status, detail)
		}
		return writeRawResponse(response.Body, f.value("out"), os.Stdout, isTTY(os.Stdout))
	})
}

// rawErrorDetail trims an error body and caps it at 500 runes without
// splitting a UTF-8 sequence.
func rawErrorDetail(body []byte) string {
	detail := strings.TrimSpace(string(body))
	if utf8.RuneCountInString(detail) > 500 {
		detail = textutil.TruncateRunes(detail, 500) + "…"
	}
	return detail
}

// writeRawResponse saves the body to out, or prints it when it looks like text.
// Binary bodies are refused on stdout so a terminal is not flooded with garbage,
// and control sequences are removed when stdout is a terminal (tty).
func writeRawResponse(body []byte, out string, stdout io.Writer, tty bool) error {
	if out != "" {
		return os.WriteFile(out, body, 0o600)
	}
	if looksBinary(body) {
		return fmt.Errorf("response appears to be binary (%d bytes); use --out FILE to save it", len(body))
	}
	if tty {
		body = []byte(textutil.Safe(string(body)))
	}
	if _, err := stdout.Write(body); err != nil {
		return err
	}
	if len(body) > 0 && body[len(body)-1] != '\n' {
		if _, err := stdout.Write([]byte("\n")); err != nil {
			return err
		}
	}
	return nil
}

func looksBinary(body []byte) bool {
	if len(body) == 0 {
		return false
	}
	return bytes.IndexByte(body, 0) >= 0 || !utf8.Valid(body)
}

type rawRequest struct {
	path    string
	body    any
	timeout time.Duration
}

func buildRawRequest(route routes.Route, f flags, stdin io.Reader) (rawRequest, error) {
	params := map[string]string{}
	for _, kv := range f.allValues("param") {
		key, value, ok := strings.Cut(kv, "=")
		if !ok || strings.TrimSpace(key) == "" {
			return rawRequest{}, usagef("bad --param %q: expected key=value", kv)
		}
		params[key] = value
	}
	path, err := route.Expand(params)
	if err != nil {
		return rawRequest{}, usagef("%v", err)
	}
	query := url.Values{}
	for _, kv := range f.allValues("query") {
		key, value, ok := strings.Cut(kv, "=")
		if !ok || strings.TrimSpace(key) == "" {
			return rawRequest{}, usagef("bad --query %q: expected key=value", kv)
		}
		query.Add(key, value)
	}
	if encoded := query.Encode(); encoded != "" {
		separator := "?"
		if strings.Contains(path, "?") {
			separator = "&"
		}
		path += separator + encoded
	}

	var body any
	if supplied := f.value("body"); supplied != "" {
		raw, err := readRawBody(supplied, stdin)
		if err != nil {
			return rawRequest{}, err
		}
		if len(raw) > 0 {
			if !json.Valid(raw) {
				return rawRequest{}, usagef("--body must be valid JSON (or @file / - reading JSON)")
			}
			if route.RequestBody == "empty" {
				return rawRequest{}, usagef("%s takes no request body", route.Method)
			}
			body = json.RawMessage(raw)
		}
	}
	timeout, err := f.secondsInRange("timeout", maxTimeoutSeconds, defaultReplyTimeout)
	if err != nil {
		return rawRequest{}, err
	}
	return rawRequest{path: path, body: body, timeout: timeout}, nil
}

func readRawBody(spec string, stdin io.Reader) ([]byte, error) {
	switch {
	case spec == "-":
		data, err := io.ReadAll(io.LimitReader(stdin, 4<<20+1))
		if err != nil {
			return nil, fmt.Errorf("read body from stdin: %w", err)
		}
		if len(data) > 4<<20 {
			return nil, usagef("--body from stdin exceeds 4 MiB")
		}
		return data, nil
	case strings.HasPrefix(spec, "@"):
		file := strings.TrimPrefix(spec, "@")
		if file == "" {
			return nil, usagef("--body @file needs a path")
		}
		handle, err := os.Open(file)
		if err != nil {
			return nil, fmt.Errorf("read body file: %w", err)
		}
		data, readErr := io.ReadAll(io.LimitReader(handle, 4<<20+1))
		closeErr := handle.Close()
		if readErr != nil {
			return nil, fmt.Errorf("read body file: %w", readErr)
		}
		if closeErr != nil {
			return nil, fmt.Errorf("read body file: %w", closeErr)
		}
		if len(data) > 4<<20 {
			return nil, usagef("--body file exceeds 4 MiB")
		}
		return data, nil
	default:
		return []byte(spec), nil
	}
}

func listRawRoutes(f flags) error {
	all, err := routes.All()
	if err != nil {
		return err
	}
	if f.has("json") {
		type entry struct {
			Method  string `json:"method"`
			HTTP    string `json:"http"`
			Path    string `json:"path"`
			Service string `json:"service,omitempty"`
		}
		out := make([]entry, len(all))
		for i, route := range all {
			out[i] = entry{Method: route.Method, HTTP: route.HTTP, Path: route.Path, Service: route.Service}
		}
		printJSON(out)
		return nil
	}
	for _, route := range all {
		_, _ = fmt.Fprintf(os.Stdout, "%s\t%s\t%s\n", route.Method, route.HTTP, route.Path)
	}
	return nil
}
