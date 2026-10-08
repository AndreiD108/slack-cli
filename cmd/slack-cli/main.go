// slack-cli is the agent-facing Slack CLI and its daemon.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/AndreiD108/slack-cli/internal/cli"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	return cli.Execute(ctx, cli.Options{
		Args:    args,
		Stdout:  os.Stdout,
		Stderr:  os.Stderr,
		Version: version,
		Deps:    newDependencies(version),
	})
}
