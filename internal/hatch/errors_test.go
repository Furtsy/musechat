package hatch

import (
	"errors"
	"fmt"
	"testing"
)

func TestIsAuth(t *testing.T) {
	yes := []error{ErrSessionInvalid, fmt.Errorf("w: %w", ErrNotLoggedIn), &HTTPError{Status: 401}, &HTTPError{Status: 403}}
	for _, err := range yes {
		if !IsAuth(err) {
			t.Errorf("IsAuth(%v) = false", err)
		}
	}
	for _, err := range []error{nil, errors.New("x"), &HTTPError{Status: 500}, &TimeoutError{Message: "slow"}} {
		if IsAuth(err) {
			t.Errorf("IsAuth(%v) = true", err)
		}
	}
}

func TestTimeoutErrorImplementsTimeout(t *testing.T) {
	var timeout interface{ Timeout() bool }
	if !errors.As(fmt.Errorf("w: %w", &TimeoutError{Message: "slow"}), &timeout) || !timeout.Timeout() {
		t.Fatal("TimeoutError not detectable through wrapping")
	}
}
