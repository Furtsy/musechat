package openaiserver

import (
	"context"
	"net"
	"net/http"
	"time"
)

// Run serves on ln until ctx is cancelled, then shuts down gracefully.
// replyTimeout is the longest a single reply may take; it sizes WriteTimeout.
func Run(ctx context.Context, ln net.Listener, h http.Handler, replyTimeout time.Duration) error {
	return RunWithQueue(ctx, ln, h, replyTimeout, DefaultQueueWait)
}
