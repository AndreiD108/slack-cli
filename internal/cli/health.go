package cli

import (
	"github.com/spf13/cobra"

	"github.com/AndreiD108/slack-cli/internal/cli/command"
)

func newHealthCmd(deps Dependencies) *cobra.Command {
	cmd := &cobra.Command{
		Use:    "health",
		Short:  "Print the running daemon's version, protocol, uptime, and vector state",
		Hidden: true,
		Long: `Print the running daemon's health reply, for scripts that wait on it:
{"version","protocol","started_at","uptime_seconds","vector"}. An absent daemon
is a daemon-class failure (exit 8). Needs no login.`,
		Args: cobra.NoArgs,
	}
	command.Finite(cmd, "health", func(cmd *cobra.Command, _ []string) (any, error) {
		c, err := deps.Daemon()
		if err != nil {
			return nil, err
		}
		return c.Health(cmd.Context())
	})
	return cmd
}
