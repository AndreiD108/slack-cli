// Package auth is the `auth` command group: the human login ceremony and
// the registry commands. Auth commands are the only CLI processes that
// decrypt the login registry.
package auth

import (
	"github.com/spf13/cobra"

	authreg "github.com/AndreiD108/slack-cli/internal/auth"
	"github.com/AndreiD108/slack-cli/internal/auth/ceremony"
	"github.com/AndreiD108/slack-cli/internal/cli/command"
	"github.com/AndreiD108/slack-cli/internal/config"
	"github.com/AndreiD108/slack-cli/internal/ipc/client"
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
	Terminal func(path string) (ceremony.Prompter, error)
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
		newResetConsentCmd(deps),
		newListCmd(deps),
		newStatusCmd(deps),
		newUseCmd(deps),
		newRemoveCmd(deps),
	)
	return group
}
