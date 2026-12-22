package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Furtsy/musechat/internal/chat"
	"github.com/Furtsy/musechat/internal/hatch"
	"github.com/Furtsy/musechat/internal/openaiserver"
	"github.com/Furtsy/musechat/internal/state"
)

const defaultServeAddr = "127.0.0.1:11435"

// serviceAsker adapts chat.Service to openaiserver.Asker. The default server
// runs one request at a time on one account, so touching the shared state
// here is safe; the pool gives each account its own serviceAsker and member
// lock.
type serviceAsker struct {
	service *chat.Service
	st      *state.State
}

func (a *serviceAsker) Ask(ctx context.Context, prompt, sessionID string, onDelta func(string)) (text, used string, err error) {
	sent := ""
	withSideSession(a.st, func() {
		text, _, used, err = a.service.SendStream(ctx, prompt, sessionID, sessionID == "", func(full string) {
			if delta, ok := growth(sent, full); ok {
				sent = full
				onDelta(delta)
			}
		})
	})
	return text, used, err
}

// growth returns the new suffix when full extends sent; a rewritten text is
// skipped so nothing is ever emitted twice.
func growth(sent, full string) (string, bool) {
	if !strings.HasPrefix(full, sent) || len(full) == len(sent) {
		return "", false
	}
	return full[len(sent):], true
}

func serveStatus(err error) (int, string) {
	if errors.Is(err, errPoolBusy) {
		return http.StatusTooManyRequests, "queue_timeout"
	}
	_, kind := classify(err)
	if kind == kindTimeout {
		return http.StatusGatewayTimeout, kind
	}
	return http.StatusBadGateway, kind
}

// emulateToolsEnabled reports whether the local gateway should emulate tool
// calling in plain text. The flag wins; the config key is the default.
func emulateToolsEnabled(f flags) bool {
	return f.has("emulate-tools") || f.cfg.ServeEmulateTools
}

func announceEmulateTools() {
	_, _ = fmt.Fprintln(os.Stderr, "emulate-tools: tool calls are emulated in plain text (one tool call per reply)")
}

func serveCommand(st *state.State, f flags, log func(string, string)) error {
	addr := f.value("addr")
	if addr == "" {
		addr = defaultServeAddr
	}
	queueWait, err := f.secondsInRange("queue-wait", 600, openaiserver.DefaultQueueWait)
	if err != nil {
		return err
	}
	insecure := f.has("insecure-bind-any")
	if err := openaiserver.CheckBind(addr, insecure); err != nil {
		return usagef("%w", err)
	}
	key, generated, err := resolveAPIKey(f)
	if err != nil {
		return err
	}
	requestLog := serveRequestLogger(f.has("log-json"))
	emulateTools := emulateToolsEnabled(f)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("cannot listen on %s: %w", addr, err)
	}
	defer func() { _ = ln.Close() }()
	if f.has("rotate") {
		return serveRotating(ln, f, log, key, generated, insecure, queueWait, requestLog)
	}
	return withConnection(st, f, log, func(_ *hatch.Client, service *chat.Service) error {
		handler, err := openaiserver.NewHandler(openaiserver.Config{
			Asker:        &serviceAsker{service: service, st: st},
			APIKey:       key,
			QueueWait:    queueWait,
			Classify:     serveStatus,
			AllowAnyHost: insecure,
			EmulateTools: emulateTools,
			LogRequests:  requestLog,
		})
		if err != nil {
			return err
		}
		announceServe(ln, key, generated, insecure)
		if emulateTools {
			announceEmulateTools()
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return openaiserver.RunWithQueue(ctx, ln, handler, service.Timeout, queueWait)
	})
}

// serveRequestLogger writes one JSON object per request to stderr. It carries
// no prompt, reply, header or query data.
func serveRequestLogger(enabled bool) func(string, string, int, time.Duration) {
	if !enabled {
		return nil
	}
	var mu sync.Mutex
	encoder := json.NewEncoder(os.Stderr)
	return func(method, path string, status int, elapsed time.Duration) {
		mu.Lock()
		defer mu.Unlock()
		_ = encoder.Encode(map[string]any{
			"time":        time.Now().Format(time.RFC3339),
			"event":       "request",
			"method":      method,
			"path":        path,
			"status":      status,
			"duration_ms": elapsed.Milliseconds(),
		})
	}
}

// announceServe prints to stderr; a generated key appears here and nowhere else.
func announceServe(ln net.Listener, key string, generated, insecure bool) {
	_, _ = fmt.Fprintf(os.Stderr, "musechat serving OpenAI-compatible API at http://%s/v1 (model id: muse)\n", ln.Addr())
	if generated {
		_, _ = fmt.Fprintf(os.Stderr, "API key (shown once): %s\n", key)
	} else {
		warnWeakAPIKey(key)
	}
	if insecure {
		_, _ = fmt.Fprintln(os.Stderr, "WARNING: --insecure-bind-any exposes your Muse account to the network. Anyone with the key can use it.")
	}
}

// serveRotating serves every saved account in turn. Connections open on first
// use, so the server starts even when some sessions have expired.
func serveRotating(ln net.Listener, f flags, log func(string, string), key string, generated, insecure bool, queueWait time.Duration, requestLog func(string, string, int, time.Duration)) error {
	pool, err := poolFromAccounts(f, log, queueWait)
	if err != nil {
		return err
	}
	defer pool.Close()
	timeout, err := f.secondsInRange("timeout", maxTimeoutSeconds, defaultReplyTimeout)
	if err != nil {
		return err
	}
	emulateTools := emulateToolsEnabled(f)
	// Every saved account gets its own backend state, so the handler may run
	// up to one request per account concurrently.
	handler, err := openaiserver.NewHandler(openaiserver.Config{Asker: pool, APIKey: key, QueueWait: queueWait, Classify: serveStatus, AllowAnyHost: insecure, EmulateTools: emulateTools, LogRequests: requestLog, MaxConcurrent: pool.Capacity()})
	if err != nil {
		return err
	}
	announceServe(ln, key, generated, insecure)
	if emulateTools {
		announceEmulateTools()
	}
	_, _ = fmt.Fprintf(os.Stderr, "rotating over %d saved accounts\n", len(pool.members))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return openaiserver.RunWithQueue(ctx, ln, handler, timeout, queueWait)
}
