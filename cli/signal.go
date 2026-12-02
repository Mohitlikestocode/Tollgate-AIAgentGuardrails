package tg

import (
	"context"
	"os"
	"os/signal"
	"syscall"
)

// notifyContext ends when the user presses Ctrl+C.
var notifyContext = func() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}
