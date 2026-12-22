//go:build unix

package browser

import (
	"context"
	"syscall"
	"testing"
	"time"
)

func TestNotifyContextCancelsOnTermAndHup(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGHUP} {
		ctx, stop := NotifyContext(context.Background())
		if err := syscall.Kill(syscall.Getpid(), sig); err != nil {
			stop()
			t.Fatal(err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Second):
			stop()
			t.Fatalf("context not cancelled by %v", sig)
		}
		stop()
	}
}
