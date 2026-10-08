package cli

import (
	"runtime"

	"github.com/spf13/cobra"

	"github.com/AndreiD108/slack-cli/internal/cli/command"
)

type versionDoc struct {
	Version string `json:"version"`
	Go      string `json:"go"`
}

func newVersionCmd(version string) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "version",
		Short: "Print the CLI build version",
		Long: `Print the CLI build version as {"schema","kind":"version","version","go"}.
Needs no daemon and no login.`,
		Args: cobra.NoArgs,
	}
	command.Finite(cmd, "version", func(*cobra.Command, []string) (any, error) {
		return versionDoc{Version: version, Go: runtime.Version()}, nil
	})
	return cmd
}
