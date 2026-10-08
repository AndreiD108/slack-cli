package main

import (
	"context"
	"log/slog"
	"os"

	"github.com/AndreiD108/slack-cli/internal/cli"
	"github.com/AndreiD108/slack-cli/internal/config"
	"github.com/AndreiD108/slack-cli/internal/daemon"
)

// newDependencies wires process services. Construction must stay free of
// side effects: anything that touches disk, network, or the daemon belongs
// inside the functions it returns.
func newDependencies(version string) cli.Dependencies {
	return cli.Dependencies{
		RunDaemon: func(ctx context.Context) error {
			return daemon.Run(ctx, daemon.Options{
				Version: version,
				Log:     slog.New(slog.NewTextHandler(os.Stderr, nil)),
			})
		},
		Paths: config.Resolve,
	}
}
