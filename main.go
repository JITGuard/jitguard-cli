// Command jitguard is the JITGuard command-line interface.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/JITGuard/jitguard-cli/internal/cli"
)

// version is set at build time via -ldflags "-X main.version=...".
var version = "0.1.0"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(cli.New(cli.Deps{
		Version: version,
		Stdout:  os.Stdout,
		Stderr:  os.Stderr,
		Getenv:  os.Getenv,
	}).Run(ctx, os.Args[1:]))
}
