package muse

import (
	"context"
	"errors"
	"fmt"

	"github.com/Furtsy/musechat/internal/hatch"
)

var (
	// ErrNotLoggedIn means no session credentials were found.
	ErrNotLoggedIn = errors.New("muse: not logged in")
	// ErrSessionExpired means Muse rejected the saved session; sign in again.
	ErrSessionExpired = errors.New("muse: session expired")
	// ErrTimeout means Muse or the network did not answer in time.
	ErrTimeout = errors.New("muse: timeout")
	// ErrConflictingOptions means Ask got InSession and NewChat together.
	ErrConflictingOptions = errors.New("muse: InSession and NewChat are mutually exclusive")
	// ErrClosed is returned by calls made after Close.
	ErrClosed = errors.New("muse: client closed")
)

// APIError is a failed HTTP exchange with Muse. Use errors.As to read Status;
// a 401 or 403 also matches ErrSessionExpired.
type APIError struct {
	// Status is the HTTP status code Muse returned.
	Status int
	err    error
}

func (e *APIError) Error() string { return e.err.Error() }
func (e *APIError) Unwrap() error { return e.err }

// wrapError tags err with the matching exported sentinel while keeping the
// original error reachable through errors.Is and errors.As.
func wrapError(err error) error {
	if err == nil {
		return nil
	}
	var timeout interface{ Timeout() bool }
	var httpErr *hatch.HTTPError
	if errors.As(err, &httpErr) {
		err = &APIError{Status: httpErr.Status, err: err}
	}
	switch {
	case errors.Is(err, hatch.ErrNotLoggedIn):
		return fmt.Errorf("%w: %w", ErrNotLoggedIn, err)
	case hatch.IsAuth(err):
		return fmt.Errorf("%w: %w", ErrSessionExpired, err)
	case errors.Is(err, context.Canceled):
		return err
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &timeout) && timeout.Timeout():
		return fmt.Errorf("%w: %w", ErrTimeout, err)
	}
	return err
}
