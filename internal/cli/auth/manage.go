package auth

import (
	"fmt"
	"net/http"
	"time"

	"github.com/spf13/cobra"

	authreg "github.com/AndreiD108/slack-cli/internal/auth"
	"github.com/AndreiD108/slack-cli/internal/cli/command"
	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/client"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

// consentFailureDelay slows guessing of a login's consent code.
var consentFailureDelay = time.Second

// Logins is the `auth list` document.
type Logins struct {
	Active *string           `json:"active"`
	Logins []authreg.Summary `json:"logins"`
}

// LoginChange is the document of a command that wrote the registry.
type LoginChange struct {
	Login  authreg.Summary      `json:"login"`
	Daemon command.DaemonReload `json:"daemon"`
}

func newListCmd(deps Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List logins without secrets",
		Long: `List every stored login without secrets: workspace, team, user, active,
expired, sync enabled, and credential generation. "active" is null when no
login is active; commands then need --login <name>.`,
		Args: cobra.NoArgs,
	}
	command.Finite(cmd, "logins", func(cmd *cobra.Command, _ []string) (any, error) {
		reg, err := load(cmd, deps)
		if err != nil {
			return nil, err
		}
		doc := Logins{Logins: reg.Summaries()}
		if reg.Active != "" {
			doc.Active = &reg.Active
		}
		return doc, nil
	})
	return cmd
}

func newStatusCmd(deps Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "status [<login>]",
		Short: "Show one login without secrets",
		Long: `Show one login without secrets: the named login, else --login, else the
active login. An expired login carries expired_at and expired_reason; it needs
a human to run ` + "`slack-cli auth login <workspace>`" + ` again.`,
		Args: cobra.MaximumNArgs(1),
	}
	command.Finite(cmd, "login", func(cmd *cobra.Command, args []string) (any, error) {
		name := command.Login(cmd)
		if len(args) == 1 {
			name = args[0]
		}
		reg, err := load(cmd, deps)
		if err != nil {
			return nil, err
		}
		l, err := reg.Resolve(name)
		if err != nil {
			return nil, err
		}
		return l.Summary(l.Name == reg.Active), nil
	})
	return cmd
}

func newUseCmd(deps Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "use <login>",
		Short: "Make a login the active one",
		Long: `Make <login> the active login: commands without --login act for it. The
daemon is asked to reload the registry; if it is not running, it loads the
change when it starts.`,
		Args: cobra.ExactArgs(1),
	}
	command.Finite(cmd, "login_selected", func(cmd *cobra.Command, args []string) (any, error) {
		reg, err := deps.Registry()
		if err != nil {
			return nil, err
		}
		sum, _, err := reg.Use(cmd.Context(), args[0])
		if err != nil {
			return nil, err
		}
		return LoginChange{Login: sum, Daemon: command.Reload(cmd.Context(), deps.Daemon)}, nil
	})
	return cmd
}

func newRemoveCmd(deps Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "remove <login>",
		Short: "Remove a login and stop its sync, or purge its workspace archive",
		Long: `Remove <login> from the registry and ask the daemon to stop its sync. Only a
human can log in again, so this needs that login's --consent-code. Archived
messages of the workspace stay on disk.

With --purge-workspace, the login stays and the daemon deletes the local
archive of its workspace instead: every stored row of the team, which the
login then syncs again from scratch. This is the fix when commands report that
the archive belongs to another user. It never contacts Slack, takes no
--consent-code, and needs the daemon running. The workspace_purged document
counts the deleted rows per table.`,
		Args: cobra.ExactArgs(1),
	}
	command.RequireConsent(cmd)
	cmd.Flags().Bool(purgeFlag, false, "keep the login; delete its workspace's local archive instead (no --consent-code)")
	command.Finite(cmd, "login_removed", func(cmd *cobra.Command, args []string) (any, error) {
		name, code := args[0], command.ConsentCode(cmd)
		if purge, _ := cmd.Flags().GetBool(purgeFlag); purge {
			if code != "" {
				return nil, failure.New(failure.Usage,
					"--purge-workspace keeps the login and takes no --consent-code",
					fmt.Sprintf("rerun `slack-cli auth remove %s --purge-workspace` without --consent-code; remove the login separately if wanted", name))
			}
			return purgeWorkspace(cmd, deps, name)
		}
		if code == "" {
			return nil, failure.New(failure.Consent,
				fmt.Sprintf("removing login %q needs its --consent-code", name),
				fmt.Sprintf("ask the human for the consent code of login %q, then rerun with --consent-code", name)).
				WithDetails(map[string]any{"login": name})
		}
		reg, err := deps.Registry()
		if err != nil {
			return nil, err
		}
		sum, _, err := reg.Remove(cmd.Context(), name, func(l *authreg.Login) error {
			return authreg.VerifyConsent(l, code)
		})
		if err != nil {
			if failure.From(err).Class == failure.Consent {
				time.Sleep(consentFailureDelay)
			}
			return nil, err
		}
		return LoginChange{Login: sum, Daemon: command.Reload(cmd.Context(), deps.Daemon)}, nil
	})
	return cmd
}

const purgeFlag = "purge-workspace"

// WorkspacePurged is the `auth remove --purge-workspace` document.
type WorkspacePurged struct {
	wire.WorkspacePurge
}

// DocumentKind implements command.Kinded.
func (WorkspacePurged) DocumentKind() string { return "workspace_purged" }

func purgeWorkspace(cmd *cobra.Command, deps Deps, name string) (any, error) {
	c, err := deps.Daemon()
	if err != nil {
		return nil, err
	}
	var reply wire.WorkspacePurge
	if err := c.Do(cmd.Context(), client.Call{
		Method: http.MethodPost, Path: wire.PathWorkspacePurge,
		Body: wire.WorkspacePurgeRequest{Login: name},
	}, &reply); err != nil {
		return nil, err
	}
	return WorkspacePurged{reply}, nil
}

func load(cmd *cobra.Command, deps Deps) (*authreg.Registry, error) {
	reg, err := deps.Registry()
	if err != nil {
		return nil, err
	}
	return reg.Load(cmd.Context())
}
