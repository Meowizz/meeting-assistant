// Command meeting-assistant запускает CLI или фоновый воркер обработки встреч.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/Meowizz/meeting-assistant/internal/cli"
)

func main() {
	// Let commands report a write error when a downstream reader closes stdout.
	signal.Ignore(syscall.SIGPIPE)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	result := cli.Run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(result)
}
