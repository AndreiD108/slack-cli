package cli

import (
	"github.com/spf13/cobra"

	"github.com/AndreiD108/slack-cli/internal/cli/command"
	"github.com/AndreiD108/slack-cli/internal/store"
)

func newVacuumCmd(deps Dependencies) *cobra.Command {
	cmd := &cobra.Command{
		Use:    "vacuum",
		Short:  "Rebuild the archive file to return the space a migration freed",
		Hidden: true,
		Long: `Rebuild the archive (SQLite VACUUM) so pages freed by a migration return to
the filesystem: {"path","bytes_before","bytes_after","seconds"}. A human runs
it with the daemon stopped; the daemon's log names it after a migration that
frees space. Refuses while the daemon holds the archive (exit 8), before the
daemon has migrated the archive to this version (exit 6), and when the
filesystem has less free space than the archive's size (exit 1). Takes
minutes on a multi-gigabyte archive. Needs no login.`,
		Args: cobra.NoArgs,
	}
	command.Finite(cmd, "vacuum", func(cmd *cobra.Command, _ []string) (any, error) {
		paths, err := deps.Paths()
		if err != nil {
			return nil, err
		}
		return store.Vacuum(cmd.Context(), paths.DataDir)
	})
	return cmd
}
