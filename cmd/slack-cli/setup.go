package main

import (
	"context"
	"log/slog"
	"os"

	authreg "github.com/AndreiD108/slack-cli/internal/auth"
	"github.com/AndreiD108/slack-cli/internal/auth/ceremony"
	"github.com/AndreiD108/slack-cli/internal/cli"
	"github.com/AndreiD108/slack-cli/internal/cli/auth"
	"github.com/AndreiD108/slack-cli/internal/config"
	"github.com/AndreiD108/slack-cli/internal/daemon"
	"github.com/AndreiD108/slack-cli/internal/ipc/client"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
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
		Paths:  config.Resolve,
		Getenv: os.Getenv,
		Registry: func() (*authreg.Manager, error) {
			paths, err := config.Resolve()
			if err != nil {
				return nil, err
			}
			return authreg.NewManager(authreg.NewStore(authreg.StoreOptions{Dir: paths.ConfigDir})), nil
		},
		Daemon: func() (*client.Client, error) {
			paths, err := config.Resolve()
			if err != nil {
				return nil, err
			}
			return client.New(paths.Socket), nil
		},
		Terminal: func(path string) (ceremony.Prompter, error) {
			return auth.NewTerminal(path, os.Stdin, os.Stderr)
		},
		SlackClient: slackapi.New,
	}
}
