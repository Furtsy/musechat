package muse

import (
	"context"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Furtsy/musechat/internal/chat"
	"github.com/Furtsy/musechat/internal/hatch"
	"github.com/Furtsy/musechat/internal/httpx"
	"github.com/Furtsy/musechat/internal/state"
)

const (
	sessionCookie  = "hatch_sess"
	sessionFile    = "session.json"
	defaultTimeout = 90 * time.Second
	maxHTTPTimeout = 25 * time.Second
	historyLimit   = 200
)

// Reply is Muse's answer to a prompt.
type Reply struct {
	// Text is the complete reply text.
	Text string
	// MessageID is Muse's id for the reply message.
	MessageID string
	// SessionID is the chat the exchange belongs to; pass it to InSession to
	// continue the conversation.
	SessionID string
}

// Chat summarizes one conversation.
type Chat struct {
	// ID is the chat id, as accepted by History and InSession.
	ID string
	// Title is the chat title.
	Title string
	// UpdatedAt is when the chat last changed; it is zero when unknown.
	UpdatedAt time.Time
}

// Roles a Message can have.
const (
	RoleUser      = "user"
	RoleAssistant = "assistant"
)

// Message is one turn of a conversation.
type Message struct {
	// ID is Muse's id for the message.
	ID string
	// Role is RoleUser or RoleAssistant.
	Role string
	// Text is the message text.
	Text string
	// Time is when Muse reported the message; it is zero when unknown.
	Time time.Time
}

type config struct {
	cookie   string
	stateDir string
	// cookieSet and stateDirSet record that the option was given, even empty.
	cookieSet, stateDirSet bool
	timeout                time.Duration
	logger                 *slog.Logger
	wsURL                  string // tests: skip bootstrap and dial this address
	// transport carries the HTTPS requests made while signing in to the chat.
	transport http.RoundTripper
}

// Option configures New.
type Option func(*config)

// WithCookie authenticates with a hatch_sess cookie value (or a Cookie header
// containing it) instead of a saved session.
//
// An empty value is an error from New (ErrNotLoggedIn), never a fallback to the
// saved session, so an unset environment variable cannot run as another account.
func WithCookie(cookie string) Option {
	return func(c *config) { c.cookie, c.cookieSet = cookie, true }
}

// WithStateDir loads the session saved by `musechat login` from dir.
//
// An empty dir is an error from New (ErrNotLoggedIn), not a fallback to the
// default state directory.
func WithStateDir(dir string) Option {
	return func(c *config) { c.stateDir, c.stateDirSet = dir, true }
}

// WithHTTPClient sends Muse's HTTPS requests through client's Transport, for a
// proxy, custom TLS roots or request logging. Only the Transport is used; the
// timeout and redirect handling stay under the SDK's control. The WebSocket that
// carries the chat does not use it.
func WithHTTPClient(client *http.Client) Option {
	return func(c *config) {
		if client != nil {
			c.transport = client.Transport
		}
	}
}

// WithTimeout sets how long Ask waits for a reply (default 90s).
func WithTimeout(d time.Duration) Option { return func(c *config) { c.timeout = d } }

// WithLogger sends diagnostics to l (verbose messages at Debug level). They
// never contain tokens or message text.
func WithLogger(l *slog.Logger) Option { return func(c *config) { c.logger = l } }

// Client talks to Muse. Create it with New and release it with Close.
type Client struct {
	cfg    config
	st     *state.State
	sem    chan struct{} // 1-buffered; held by the call using the shared connection and state
	hatch  *hatch.Client
	svc    *chat.Service
	closed atomic.Bool
	ctx    context.Context // cancelled by Close; every call derives from it
	cancel context.CancelFunc
}

// New builds a Client. It validates credentials but does not touch the
// network; the connection opens on first use. Without WithCookie or
// WithStateDir the session saved in the default musechat state directory is used.
func New(opts ...Option) (*Client, error) {
	cfg := config{timeout: defaultTimeout}
	for _, opt := range opts {
		opt(&cfg)
	}
	if cfg.timeout <= 0 {
		cfg.timeout = defaultTimeout
	}
	st, err := loadState(cfg)
	if err != nil {
		return nil, err
	}
	if !st.LoggedIn() {
		return nil, ErrNotLoggedIn
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Client{cfg: cfg, st: &st, sem: make(chan struct{}, 1), ctx: ctx, cancel: cancel}, nil
}

// callContext returns ctx that is also cancelled when the Client is closed.
func (c *Client) callContext(ctx context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(c.ctx, cancel)
	return ctx, func() { stop(); cancel() }
}

// acquire takes the call slot, giving up as soon as ctx (which already follows
// Close) is done, so a waiting call is never held up by a slower one.
func (c *Client) acquire(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case c.sem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *Client) release() { <-c.sem }

// fail maps err for the caller: after Close every failure is ErrClosed.
func (c *Client) fail(err error) error {
	if c.closed.Load() {
		return ErrClosed
	}
	return wrapError(err)
}

func loadState(cfg config) (state.State, error) {
	switch {
	case cfg.cookieSet:
		if strings.TrimSpace(cfg.cookie) == "" {
			return state.Empty(), ErrNotLoggedIn
		}
		st := state.Empty()
		st.Cookies = parseCookie(cfg.cookie)
		return st, nil
	case cfg.stateDirSet:
		if cfg.stateDir == "" {
			return state.Empty(), ErrNotLoggedIn
		}
		return state.LoadFile(filepath.Join(cfg.stateDir, sessionFile))
	}
	return state.Load()
}

// parseCookie accepts a bare hatch_sess value or a "name=value; ..." header.
// Input is a header only if it contains "hatch_sess=" or ";"; anything else
// (including values with "=" padding) is the whole value.
func parseCookie(raw string) map[string]string {
	raw = strings.TrimSpace(raw)
	if !strings.Contains(raw, sessionCookie+"=") && !strings.Contains(raw, ";") {
		return map[string]string{sessionCookie: raw}
	}
	cookies := map[string]string{}
	for _, pair := range strings.Split(raw, ";") {
		if name, value, ok := strings.Cut(strings.TrimSpace(pair), "="); ok && name != "" {
			cookies[name] = value
		}
	}
	return cookies
}

// withService runs fn on the connected service while holding the call slot.
// ctx given to fn also follows Close. Every error leaves through fail once.
func (c *Client) withService(ctx context.Context, fn func(ctx context.Context) error) error {
	ctx, cancel := c.callContext(ctx)
	defer cancel()
	if err := c.acquire(ctx); err != nil {
		return c.fail(err)
	}
	defer c.release()
	if err := c.ready(ctx); err != nil {
		return c.fail(err)
	}
	if err := fn(ctx); err != nil {
		return c.fail(err)
	}
	return nil
}

func (c *Client) logf(message, level string) {
	if c.cfg.logger == nil {
		return
	}
	if level == "verbose" {
		c.cfg.logger.Debug(message)
		return
	}
	c.cfg.logger.Info(message)
}

// ready connects on first use. The caller holds the call slot. It returns raw
// errors; withService maps them once through fail.
func (c *Client) ready(ctx context.Context) error {
	if c.closed.Load() {
		return ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if c.svc != nil {
		return nil
	}
	httpClient := httpx.New(c.st.Cookies, c.st.AccessToken)
	httpClient.Timeout = min(c.cfg.timeout, maxHTTPTimeout)
	httpClient.Transport = c.cfg.transport
	var client *hatch.Client
	if c.cfg.wsURL != "" {
		client = hatch.NewWithURL(c.st, httpClient, c.cfg.wsURL, c.cfg.timeout, c.logf)
	} else {
		client = hatch.New(c.st, httpClient, c.cfg.timeout, c.logf)
	}
	if err := client.ConnectContext(ctx); err != nil {
		client.Close()
		return err
	}
	c.hatch, c.svc = client, chat.New(client, c.st, c.cfg.timeout, c.logf)
	return nil
}

// Close cancels calls in progress (they return ErrClosed) and ends the
// connection. It is safe to call more than once.
func (c *Client) Close() error {
	c.closed.Store(true)
	c.cancel()
	c.sem <- struct{}{} // calls in progress were cancelled and release it promptly
	defer c.release()
	if c.hatch != nil {
		c.hatch.Close()
		c.hatch, c.svc = nil, nil
	}
	return nil
}

type askConfig struct {
	session string
	newChat bool
	onDelta func(string)
}

// AskOption configures Ask.
type AskOption func(*askConfig)

// InSession continues the chat with the given id. It cannot be combined with
// NewChat; Ask then returns ErrConflictingOptions.
func InSession(id string) AskOption { return func(a *askConfig) { a.session = id } }

// NewChat starts a fresh chat instead of continuing the current one.
func NewChat() AskOption { return func(a *askConfig) { a.newChat = true } }

// OnDelta calls fn with each new piece of the reply as it grows. Muse is polled,
// so pieces may be large and the full text can arrive in one call. fn runs on a
// separate goroutine, never while the Client holds its call slot, and has returned
// for every piece by the time Ask returns. It must not call methods of the
// Client: a slow or re-entrant callback stalls or deadlocks the exchange.
func OnDelta(fn func(string)) AskOption { return func(a *askConfig) { a.onDelta = fn } }

// Ask sends prompt and waits for the complete reply. Without InSession or
// NewChat it continues the chat this Client used last (or starts one).
func (c *Client) Ask(ctx context.Context, prompt string, opts ...AskOption) (Reply, error) {
	var a askConfig
	for _, opt := range opts {
		opt(&a)
	}
	if a.newChat && a.session != "" {
		return Reply{}, ErrConflictingOptions
	}
	if a.onDelta == nil {
		return c.ask(ctx, prompt, a, nil)
	}
	// Callbacks run on their own goroutine, never while holding the call slot, and have all
	// finished by the time Ask returns.
	deltas := make(chan string, 64)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for piece := range deltas {
			a.onDelta(piece)
		}
	}()
	reply, err := c.ask(ctx, prompt, a, deltas)
	close(deltas)
	<-done
	return reply, err
}

func (c *Client) ask(ctx context.Context, prompt string, a askConfig, deltas chan<- string) (reply Reply, err error) {
	err = c.withService(ctx, func(ctx context.Context) error {
		var onPartial func(string)
		if deltas != nil {
			onPartial = deltaOf(func(piece string) {
				select {
				case deltas <- piece:
				case <-ctx.Done():
				}
			})
		}
		text, messageID, sessionID, err := c.svc.SendStream(ctx, prompt, a.session, a.newChat, onPartial)
		reply = Reply{Text: text, MessageID: messageID, SessionID: sessionID}
		return err
	})
	if err != nil {
		return Reply{}, err
	}
	return reply, nil
}

// deltaOf turns "full text so far" updates into increments. If the text was
// rewritten rather than extended, the whole new text is passed on.
func deltaOf(fn func(string)) func(string) {
	previous := ""
	return func(full string) {
		if rest, ok := strings.CutPrefix(full, previous); ok {
			if rest != "" {
				fn(rest)
			}
		} else {
			fn(full)
		}
		previous = full
	}
}

// Chats lists your conversations, newest first.
func (c *Client) Chats(ctx context.Context) (chats []Chat, err error) {
	err = c.withService(ctx, func(ctx context.Context) error {
		sessions, err := c.svc.ListSessionsContext(ctx)
		if err != nil {
			return err
		}
		chats = make([]Chat, len(sessions))
		for i, s := range sessions {
			chats[i] = Chat{ID: s.SessionID, Title: s.Title, UpdatedAt: parseTime(s.UpdatedAt)}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return chats, nil
}

// History returns up to the last 200 messages of a chat, oldest first. An
// empty sessionID means the chat this Client used last.
func (c *Client) History(ctx context.Context, sessionID string) (messages []Message, err error) {
	err = c.withService(ctx, func(ctx context.Context) error {
		previous := c.st.CurrentSession
		defer func() { c.st.CurrentSession = previous }()
		events, err := c.svc.HistoryContext(ctx, sessionID, historyLimit)
		if err != nil {
			return err
		}
		messages = make([]Message, 0, len(events))
		for _, e := range events {
			if e.Text == "" || (e.Role != RoleUser && e.Role != RoleAssistant) {
				continue
			}
			messages = append(messages, Message{ID: e.ID, Role: e.Role, Text: e.Text, Time: e.Time()})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return messages, nil
}

func parseTime(value string) time.Time {
	t, _ := time.Parse(time.RFC3339, value) // accepts fractional seconds too
	return t
}
