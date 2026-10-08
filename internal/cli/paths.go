package cli

import (
	"github.com/spf13/cobra"

	"github.com/AndreiD108/slack-cli/internal/cli/command"
)

func newPathsCmd(deps Dependencies) *cobra.Command {
	cmd := &cobra.Command{
		Use:    "paths",
		Short:  "Print the daemon socket, data, and configuration paths",
		Hidden: true,
		Long: `Print the paths this environment resolves, for scripts that must not
re-derive them: {"socket","data_dir","config_dir"}. Honors SLACK_CLI_SOCKET,
SLACK_CLI_DATA_DIR, SLACK_CLI_CONFIG_DIR, and the XDG variables. Creates nothing.`,
		Args: cobra.NoArgs,
	}
	command.Finite(cmd, "paths", func(*cobra.Command, []string) (any, error) {
		return deps.Paths()
	})
	return cmd
}
