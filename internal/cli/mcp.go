package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/Furtsy/musechat/internal/chat"
	"github.com/Furtsy/musechat/internal/hatch"
	"github.com/Furtsy/musechat/internal/mcpserver"
	"github.com/Furtsy/musechat/internal/state"
)

// mcpBackend adapts chat.Service to mcpserver.Backend. The MCP server runs
// tool calls concurrently, so a capacity-one semaphore serializes asks: they
// share one connection and swap st.CurrentSession. Each ask runs in its own
// side chat unless the client passes a session id, so the CLI's current chat
// stays put.
//
// The connection opens on the first tool call, not at startup, so a client can
// initialize and list tools without a session and gets the sign-in problem as
// a readable tool error instead of a server that exits.
type mcpBackend struct {
	service *chat.Service
	// sender is service in production; tests substitute a fake.
	sender streamSender
	st     *state.State
	// askSem is a capacity-one semaphore; waiting on it respects ctx.
	askOnce sync.Once
	askSem  chan struct{}
	closed  atomic.Bool
	// dial opens the connection on first use; nil when sender is preset.
	dial   func() (*hatch.Client, *chat.Service, error)
	client *hatch.Client
}

// errMCPBackendClosed is returned to callers that acquire the slot after close
// has begun.
var errMCPBackendClosed = errors.New("the MCP backend is closed")

func (b *mcpBackend) semaphore() chan struct{} {
	b.askOnce.Do(func() { b.askSem = make(chan struct{}, 1) })
	return b.askSem
}

// acquire takes the single-connection slot, waiting until it is free or ctx
// ends. The release function returns the slot.
func (b *mcpBackend) acquire(ctx context.Context) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	sem := b.semaphore()
	select {
	case sem <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if b.closed.Load() {
		<-sem
		return nil, errMCPBackendClosed
	}
	if err := ctx.Err(); err != nil {
		<-sem
		return nil, err
	}
	return func() { <-sem }, nil
}

// ready opens the connection if it is not open yet. Callers hold the slot.
func (b *mcpBackend) ready() error {
	if b.sender != nil {
		return nil
	}
	client, service, err := b.dial()
	if err != nil {
		return err
	}
	b.client, b.service, b.sender = client, service, service
	return nil
}

func (b *mcpBackend) close() {
	b.closed.Store(true)
	sem := b.semaphore()
	sem <- struct{}{}
	defer func() { <-sem }()
	if b.client != nil {
		b.client.Close()
	}
}

func (b *mcpBackend) Ask(ctx context.Context, prompt, sessionID string) (text, used string, err error) {
	release, err := b.acquire(ctx)
	if err != nil {
		return "", "", err
	}
	defer release()
	if err := b.ready(); err != nil {
		return "", "", err
	}
	if err := ctx.Err(); err != nil {
		return "", "", err
	}
	withSideSession(b.st, func() { text, _, used, err = b.sender.SendStream(ctx, prompt, sessionID, sessionID == "", nil) })
	return text, used, err
}

func (b *mcpBackend) Chats(ctx context.Context, limit int) ([]mcpserver.Chat, error) {
	// Ask swaps b.st.CurrentSession and b.st.Sessions while it runs, and the
	// MCP server calls tools concurrently; hold the same slot so listing never
	// reads the slices mid-swap.
	release, err := b.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	if err := b.ready(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	sessions, err := b.service.ListSessionsContext(ctx)
	if err != nil {
		return nil, err
	}
	if limit > 0 && len(sessions) > limit {
		sessions = sessions[:limit]
	}
	chats := make([]mcpserver.Chat, len(sessions))
	for i, s := range sessions {
		chats[i] = mcpserver.Chat{ID: s.SessionID, Title: s.Title, UpdatedAt: s.UpdatedAt}
	}
	return chats, nil
}

// History reads one chat's messages. History selects the chat as a side
// effect, so it runs in a side session under the same slot as Ask.
func (b *mcpBackend) History(ctx context.Context, sessionID string, limit int) ([]mcpserver.Message, error) {
	release, err := b.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	if err := b.ready(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var events []chat.Event
	withSideSession(b.st, func() { events, err = b.service.HistoryContext(ctx, sessionID, limit) })
	if err != nil {
		return nil, err
	}
	messages := make([]mcpserver.Message, 0, len(events))
	for _, event := range events {
		if strings.TrimSpace(event.Text) == "" {
			continue
		}
		messages = append(messages, mcpserver.Message{ID: event.ID, Role: event.Role, Text: event.Text})
	}
	return messages, nil
}

// confineDir keeps a directory chosen by an MCP client inside the process
// working directory. A tool call is model-controlled, so without this a
// prompt-injected client could export transcripts to any writable folder or
// search the whole disk. Symlinks are resolved before the containment check.
func confineDir(dir string) (string, error) {
	root, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("cannot determine the working directory: %w", err)
	}
	return confineTo(root, dir)
}

func confineTo(root, dir string) (string, error) {
	if strings.TrimSpace(dir) == "" {
		dir = defaultExportDir
	}
	if strings.ContainsRune(dir, 0) {
		return "", fmt.Errorf("dir contains a NUL byte")
	}
	if isUNCDevicePath(dir) {
		return "", fmt.Errorf("dir must be a local path inside the current directory")
	}
	root, err := filepath.EvalSymlinks(filepath.Clean(root))
	if err != nil {
		return "", fmt.Errorf("cannot resolve the working directory: %w", err)
	}
	if err := checkBroadRoot(root); err != nil {
		return "", err
	}
	target := dir
	if !filepath.IsAbs(target) {
		target = filepath.Join(root, target)
	}
	if isUNCDevicePath(target) {
		return "", fmt.Errorf("dir must be inside the current directory")
	}
	target, err = resolveExistingPath(filepath.Clean(target))
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(root, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("dir must be inside the current directory")
	}
	return target, nil
}

// checkBroadRoot refuses to confine tool access to a filesystem root, a user's
// home directory, or an ancestor of home: such roots expose the whole machine
// or all personal files to a model-controlled tool call.
func checkBroadRoot(root string) error {
	root = filepath.Clean(root)
	if filepath.Dir(root) == root {
		return fmt.Errorf("refusing to use a filesystem root as the MCP working directory; start musechat from a project directory")
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return nil
	}
	home = filepath.Clean(home)
	if resolved, err := filepath.EvalSymlinks(home); err == nil {
		home = resolved
	}
	if pathContains(root, home) {
		return fmt.Errorf("refusing to use your home directory (or a parent of it) as the MCP working directory; start musechat from a project directory")
	}
	return nil
}

// pathContains reports whether target is root or lies below it.
func pathContains(root, target string) bool {
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		root, target = strings.ToLower(root), strings.ToLower(target)
	}
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// isUNCDevicePath reports whether p starts with a UNC or Windows device
// prefix. Both slashes count as separators on Windows, so "\\server\share",
// "//server/share", "\\.\pipe\x" and "\\?\GLOBALROOT" all match. Such paths
// must be refused before any filesystem call: resolving one can send NTLM
// credentials to a remote host or hang on a device.
func isUNCDevicePath(p string) bool {
	return strings.HasPrefix(strings.ReplaceAll(p, "/", `\`), `\\`)
}

// resolveExistingPath resolves symlinks in the longest existing prefix and
// keeps the not-yet-created suffix, so an export target may be new.
func resolveExistingPath(path string) (string, error) {
	var rest []string
	for {
		if isUNCDevicePath(path) {
			return "", fmt.Errorf("path must be a local path")
		}
		resolved, err := filepath.EvalSymlinks(path)
		if err == nil {
			for i := len(rest) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, rest[i])
			}
			return resolved, nil
		}
		parent := filepath.Dir(path)
		if parent == path {
			return "", fmt.Errorf("cannot resolve %s: %w", path, err)
		}
		rest = append(rest, filepath.Base(path))
		path = parent
	}
}

// Search scans exported files on disk; it needs no connection.
func (b *mcpBackend) Search(ctx context.Context, text, dir string, limit int) ([]mcpserver.SearchHit, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	query, err := parseSearchQuery(text)
	if err != nil {
		return nil, err
	}
	dir, err = confineDir(dir)
	if err != nil {
		return nil, err
	}
	hits, err := searchDirContext(ctx, dir, query, io.Discard, searchOptions{skipSecrets: true, redact: true})
	if err != nil {
		return nil, err
	}
	if limit > 0 && len(hits) > limit {
		hits = hits[:limit]
	}
	out := make([]mcpserver.SearchHit, len(hits))
	for i, hit := range hits {
		matches := make([]mcpserver.MatchLine, len(hit.Matches))
		for j, match := range hit.Matches {
			matches[j] = mcpserver.MatchLine{Line: match.Line, Text: match.Text}
		}
		out[i] = mcpserver.SearchHit{File: hit.File, Score: hit.Score, Updated: hit.Updated, Matches: matches}
	}
	return out, nil
}

// Export writes chats to disk under the ask slot: History picks a chat as a
// side effect. Progress is discarded because stdout is the MCP protocol.
func (b *mcpBackend) Export(ctx context.Context, opts mcpserver.ExportOptions) ([]mcpserver.ExportedFile, error) {
	release, err := b.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	if err := b.ready(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dir, err := confineDir(opts.Dir)
	if err != nil {
		return nil, err
	}
	options := exportOptions{
		dir:      dir,
		format:   cmp.Or(opts.Format, "md"),
		session:  opts.Session,
		progress: io.Discard,
		ctx:      ctx,
	}
	var files []exportedFile
	var exportErr error
	withSideSession(b.st, func() { files, exportErr = runExport(b.service, options) })
	if exportErr != nil {
		return nil, exportErr
	}
	out := make([]mcpserver.ExportedFile, len(files))
	for i, file := range files {
		out[i] = mcpserver.ExportedFile{SessionID: file.SessionID, Title: file.Title, Path: file.Path, Messages: file.Messages}
	}
	return out, nil
}

// mcpCommand serves MCP over stdin/stdout, or over loopback HTTP with --http.
// Stdout carries protocol messages only; every log line goes to stderr.
func mcpCommand(st *state.State, f flags, log func(string, string)) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	backend := &mcpBackend{st: st, dial: func() (*hatch.Client, *chat.Service, error) { return connect(st, f, log) }}
	defer backend.close()
	if f.has("insecure-bind-any") {
		_, _ = fmt.Fprintln(os.Stderr, "WARNING: --insecure-bind-any disables the Host (DNS-rebinding) check; only use it on a trusted network.")
	}
	server := &mcpserver.Server{Backend: backend, Version: resolvedVersion(), AllowAnyHost: f.has("insecure-bind-any")}
	var err error
	if addr := f.value("http"); addr != "" {
		err = serveMCPHTTP(ctx, server, f, addr)
	} else {
		err = server.Serve(ctx, os.Stdin, os.Stdout)
	}
	if backend.client == nil {
		return err // never connected: nothing to save
	}
	return saveAfter(st, err)
}

// serveMCPHTTP binds a loopback address and serves the MCP HTTP transport until
// the context ends. The key follows the same precedence as `serve`.
func serveMCPHTTP(ctx context.Context, server *mcpserver.Server, f flags, addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return usagef("--http must be a loopback host:port, not %q", addr)
	}
	if host != "localhost" {
		ip := net.ParseIP(host)
		if ip == nil || !ip.IsLoopback() {
			return usagef("--http must bind a loopback address such as 127.0.0.1:11436")
		}
	}
	key, generated, err := resolveAPIKey(f)
	if err != nil {
		return err
	}
	handler, err := server.HTTPHandler(key)
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("cannot listen on %s: %w", addr, err)
	}
	defer func() { _ = ln.Close() }()
	_, _ = fmt.Fprintf(os.Stderr, "musechat MCP over HTTP at http://%s/mcp\n", ln.Addr())
	if generated {
		_, _ = fmt.Fprintf(os.Stderr, "API key (shown once): %s\n", key)
	} else {
		warnWeakAPIKey(key)
	}
	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      mcpserver.CallTimeout + 30*time.Second,
		IdleTimeout:       60 * time.Second,
	}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		_ = srv.Close()
		return err
	}
	return nil
}
