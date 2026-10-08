package main

import (
	"github.com/AndreiD108/slack-cli/internal/cli"
	"github.com/AndreiD108/slack-cli/internal/daemon"
)

// newDependencies wires process services. Construction must stay free of
// side effects: anything that touches disk, network, or the daemon belongs
// inside the functions it returns.
func newDependencies() cli.Dependencies {
	return cli.Dependencies{
		RunDaemon: daemon.Run,
	}
}
