package agent

import (
	"bufio"
	"context"
	"strings"
	"testing"
	"time"
)

func contextWithTimeout(t *testing.T, d time.Duration) (context.Context, context.CancelFunc) {
	t.Helper()
	return context.WithTimeout(t.Context(), d)
}

func approverReader(s string) *bufio.Reader { return bufio.NewReader(strings.NewReader(s)) }

// PlanWrite prepares a full-file write. A secrets-like target is refused with a
// *SecretError.
func (t *Tools) PlanWrite(p, content string) (Change, error) { return t.planWrite(p, content, false) }

// PlanReplace prepares an exact, unique text replacement. A secrets-like target
// is refused with a *SecretError.
func (t *Tools) PlanReplace(p, old, new string) (Change, error) {
	return t.planReplace(p, old, new, false)
}
