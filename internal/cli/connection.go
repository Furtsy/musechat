package cli

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/Furtsy/musechat/internal/chat"
	"github.com/Furtsy/musechat/internal/hatch"
	"github.com/Furtsy/musechat/internal/httpx"
	"github.com/Furtsy/musechat/internal/state"
)

const (
	// sessionCookie is the cookie that proves a signed-in Muse web session.
	sessionCookie = "hatch_sess"

	defaultReplyTimeout = 90 * time.Second
	maxTimeoutSeconds   = 3600
	maxHTTPTimeout      = 25 * time.Second
	connectAttempts     = 3
	connectRetryDelay   = 750 * time.Millisecond
)

// errStateChanged tells withConnection that an account command already wrote
// the state file; saving the pre-command snapshot would undo it.
var errStateChanged = errors.New("state changed by account command")

// errSkipSave means the interactive loop already saved its state. Saving a
// snapshot after it exits could race with an in-flight request goroutine.
var errSkipSave = errors.New("state already saved")

func makeRuntime(st *state.State, f flags) (*httpx.Client, time.Duration, error) {
	timeout, err := f.secondsInRange("timeout", maxTimeoutSeconds, defaultReplyTimeout)
	if err != nil {
		return nil, 0, err
	}
	client := httpx.New(st.Cookies, st.AccessToken)
	if f.cfg.Proxy != "" {
		transport, err := httpx.ProxyTransport(f.cfg.Proxy)
		if err != nil {
			return nil, 0, err
		}
		client.Transport = transport
	}
	return client, timeout, nil
}

func connect(st *state.State, f flags, log func(string, string)) (*hatch.Client, *chat.Service, error) {
	httpClient, timeout, err := makeRuntime(st, f)
	if err != nil {
		return nil, nil, err
	}
	httpClient.Timeout = min(timeout, maxHTTPTimeout)
	for attempt := 1; ; attempt++ {
		client := hatch.New(st, httpClient, timeout, log)
		err := client.Connect()
		if err == nil {
			service := chat.New(client, st, timeout, log)
			if retry := f.cfg.StartupRetryDuration(); retry > 0 {
				service.StartupRetryWindow = retry
			}
			return client, service, nil
		}
		client.Close()
		// Retrying cannot fix an expired or missing session; fail at once.
		if attempt == connectAttempts || hatch.IsAuth(err) {
			return nil, nil, err
		}
		log(fmt.Sprintf("Connection attempt failed: %v; retrying...", err), "verbose")
		time.Sleep(time.Duration(attempt) * connectRetryDelay)
	}
}

// askFunc sends one prompt to Muse and returns the reply.
type askFunc func(prompt string) (string, error)

// streamSender is the part of chat.Service that the side-chat adapters use;
// tests substitute a fake.
type streamSender interface {
	SendStream(ctx context.Context, prompt, sessionID string, newSession bool, onPartial func(string)) (string, string, string, error)
}

// withSideSession runs fn, which may start or select other chats, and then
// restores the user's current chat and local chat list. Side chats are thus
// neither selected nor saved when withConnection writes the state.
func withSideSession(st *state.State, fn func()) {
	previous, sessions := st.CurrentSession, slices.Clone(st.Sessions)
	defer func() { st.CurrentSession, st.Sessions = previous, sessions }()
	fn()
}

// sideAsk sends each prompt in a fresh side chat.
func sideAsk(st *state.State, service *chat.Service) askFunc {
	return func(prompt string) (text string, err error) {
		withSideSession(st, func() { text, _, _, err = service.Send(prompt, "", true) })
		return text, err
	}
}

func withConnection(st *state.State, f flags, log func(string, string), fn func(*hatch.Client, *chat.Service) error) error {
	client, service, err := connect(st, f, log)
	if err != nil {
		return err
	}
	defer client.Close()
	return saveAfter(st, fn(client, service))
}

// saveAfter saves st even when a command failed, so refreshed tokens, the VM
// identity and newly created sessions survive transient errors and retries do
// not create orphan chats. The command's error still takes precedence.
func saveAfter(st *state.State, err error) error {
	if errors.Is(err, errStateChanged) || errors.Is(err, errSkipSave) {
		return nil
	}
	if saveErr := state.Save(st); saveErr != nil {
		if err != nil {
			return errors.Join(err, saveErr)
		}
		return saveErr
	}
	return err
}
