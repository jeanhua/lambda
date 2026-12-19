// Command lambda is the command line frontend of Lambda.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/jeanhua/lambda/internal/cli"
)

// These values are injected at build time via -ldflags "-X main.version=...".
var (
	version   = "dev"
	commit    = ""
	buildDate = ""
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(cli.Execute(ctx, version, commit, buildDate))
}
