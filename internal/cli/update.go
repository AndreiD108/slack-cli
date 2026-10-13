package cli

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/AndreiD108/slack-cli/internal/cli/command"
	"github.com/AndreiD108/slack-cli/internal/failure"
)

type updateDoc struct {
	Previous string `json:"previous"`
	Version  string `json:"version"`
	Updated  bool   `json:"updated"`
}

func newUpdateCmd(version string) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "update",
		Short: "Install the latest release over this installed copy",
		Long: `Install the latest GitHub release over this installed copy and restart the
daemon: {"schema","kind":"update","previous","version","updated"}. Runs the
installer kept beside the binary, which verifies the release checksum and keeps
the companion skill choice. updated is false when the latest release was
already installed. Never runs on its own. Refuses a copy not installed by
install.sh (exit 5) and a source install, which updates from its checkout
(exit 6). Needs no login.`,
		Args: cobra.NoArgs,
	}
	command.Finite(cmd, "update", func(cmd *cobra.Command, _ []string) (any, error) {
		exe, err := os.Executable()
		if err != nil {
			return nil, failure.Wrap(failure.Internal, "cannot locate the running slack-cli binary", "run bash ~/.local/lib/slack-cli/assets/scripts/install/install.sh", err)
		}
		return update(cmd.Context(), exe, version)
	})
	return cmd
}

func update(ctx context.Context, exe, current string) (updateDoc, error) {
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	assets := filepath.Join(filepath.Dir(exe), "assets")
	installer := filepath.Join(assets, "scripts", "install", "install.sh")
	if _, err := os.Stat(installer); err != nil {
		return updateDoc{}, failure.New(failure.NotFound, "this slack-cli was not installed by install.sh, so it has no installer to update with",
			"install a release with the install command in the README")
	}
	if _, err := os.Stat(filepath.Join(assets, "VERSION")); err != nil {
		return updateDoc{}, failure.New(failure.Conflict, "this slack-cli was built from a source checkout",
			"run bash scripts/install/install.sh --source in the checkout")
	}
	// Detached from cancellation so an interrupt cannot leave a half-replaced install.
	out, err := exec.CommandContext(context.WithoutCancel(ctx), "bash", installer).CombinedOutput()
	if err != nil {
		return updateDoc{}, failure.New(failure.Internal, "the installer failed: "+installerError(out),
			"run bash "+installer+" to see its full output")
	}
	installed, err := os.ReadFile(filepath.Join(assets, "VERSION"))
	if err != nil {
		return updateDoc{}, failure.Wrap(failure.Internal, "the installer finished but left no installed version", "run slack-cli version", err)
	}
	version := strings.TrimSpace(string(installed))
	return updateDoc{Previous: current, Version: version, Updated: version != current}, nil
}

func installerError(out []byte) string {
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if msg, ok := strings.CutPrefix(lines[i], "[install] ERROR: "); ok {
			return msg
		}
	}
	return "no error message; it exited unsuccessfully"
}
