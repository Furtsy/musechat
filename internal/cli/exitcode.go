package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"

	"github.com/Furtsy/musechat/internal/hatch"
)

// Process exit codes. Documented in the usage text; keep both in sync.
const (
	exitOK        = 0
	exitRuntime   = 1
	exitUsage     = 2
	exitAuth      = 3
	exitNetwork   = 4
	exitInterrupt = 130
)

// Machine-readable error kinds used in --json error output.
const (
	kindRuntime     = "runtime"
	kindUsage       = "usage"
	kindAuth        = "auth_expired"
	kindNetwork     = "network"
	kindTimeout     = "timeout"
	kindInterrupted = "interrupted"
)

// usageError marks a mistake in the command line (bad flag, missing argument).
type usageError struct{ err error }

func (e *usageError) Error() string { return e.err.Error() }
func (e *usageError) Unwrap() error { return e.err }

// usagef builds a usage error; a %w operand stays reachable through errors.Is.
func usagef(format string, args ...any) error {
	return &usageError{err: fmt.Errorf(format, args...)}
}

// classify maps an error to its exit code and --json error kind.
func classify(err error) (code int, kind string) {
	var usage *usageError
	var timeout interface{ Timeout() bool }
	var netErr net.Error
	switch {
	case err == nil:
		return exitOK, ""
	case errors.As(err, &usage):
		return exitUsage, kindUsage
	case errors.Is(err, context.Canceled):
		return exitInterrupt, kindInterrupted
	case hatch.IsAuth(err):
		return exitAuth, kindAuth
	case errors.As(err, &timeout) && timeout.Timeout():
		return exitNetwork, kindTimeout
	case errors.As(err, &netErr), errors.Is(err, io.ErrUnexpectedEOF):
		return exitNetwork, kindNetwork
	}
	return exitRuntime, kindRuntime
}
