package cli

import (
	"github.com/spf13/cobra"

	"github.com/AndreiD108/slack-cli/internal/cli/command"
)

func newDaemonCmd(deps Dependencies) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "daemon",
		Short: "Run the slack-cli daemon in the foreground",
		Long: `Run the daemon in the foreground until SIGINT or SIGTERM, then shut down
and exit 0. The installed service unit runs this; agents do not start it.
Writes nothing to stdout.`,
		Args: cobra.NoArgs,
	}
	command.Service(cmd, func(cmd *cobra.Command, _ []string) error {
		return deps.RunDaemon(cmd.Context())
	})
	return cmd
}
