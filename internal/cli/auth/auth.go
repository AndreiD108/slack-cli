// Package auth is the `auth` command group: the human login ceremony and
// the registry commands. Auth commands are the only CLI processes that
// decrypt the login registry.
package auth

import (
	"context"

	"github.com/spf13/cobra"

	authreg "github.com/AndreiD108/slack-cli/internal/auth"
	"github.com/AndreiD108/slack-cli/internal/auth/ceremony"
	"github.com/AndreiD108/slack-cli/internal/cli/command"
	"github.com/AndreiD108/slack-cli/internal/config"
	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/client"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
)

// Deps are the services the group uses; every field is called only inside a
// command body.
type Deps struct {
	Paths    func() (config.Paths, error)
	Getenv   func(string) string
	Registry func() (*authreg.Manager, error)
	Daemon   func() (*client.Client, error)
	// Terminal returns the human's terminal, or a usage failure when there is none.
	Terminal func() (ceremony.Prompter, error)
	// SlackClient builds the ceremony's Slack client.
	SlackClient func(slackapi.Options) *slackapi.Client
}

const groupLong = `Manage Slack logins. A human logs in once per workspace with
` + "`slack-cli auth login <workspace>`" + `, which needs a terminal; agents read logins
with list and status. Each login has a consent code that only the human knows.`

// NewGroup builds the auth command group.
func NewGroup(deps Deps) *cobra.Command {
	group := command.Group("auth", "Manage Slack logins", groupLong)
	group.AddCommand(
		newLoginCmd(deps),
		newListCmd(deps),
		newStatusCmd(deps),
		newUseCmd(deps),
		newRemoveCmd(deps),
	)
	return group
}

// DaemonReload reports whether the daemon picked up a registry write.
type DaemonReload struct {
	Reloaded bool   `json:"reloaded"`
	Revision uint64 `json:"revision,omitempty"`
	Note     string `json:"note,omitempty"`
	NextStep string `json:"next_step,omitempty"`
}

// reload asks the daemon to re-read the registry. The registry write has
// already succeeded, so a daemon problem is reported, not failed.
func reload(ctx context.Context, deps Deps) DaemonReload {
	c, err := deps.Daemon()
	if err == nil {
		var reply wire.Reload
		if reply, err = c.Reload(ctx); err == nil {
			return DaemonReload{Reloaded: true, Revision: reply.Revision}
		}
	}
	f := failure.From(err)
	return DaemonReload{
		Note:     "the registry is saved; the daemon did not reload it (" + f.Message + "); a daemon loads the registry when it starts",
		NextStep: f.NextStep,
	}
}
