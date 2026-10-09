// Package content holds the content command groups: conversations, members,
// messages, threads, reactions, and attempts. Reads answer from the daemon's
// local archive and never from Slack; writes go to Slack through the daemon
// behind the consent code.
package content

import (
	"github.com/spf13/cobra"

	"github.com/AndreiD108/slack-cli/internal/ipc/client"
)

// Deps are the services the groups use; every field is called only inside a
// command body.
type Deps struct {
	Daemon func() (*client.Client, error)
}

// NewGroups builds the conversations, members, messages, threads, reactions,
// and attempts groups.
func NewGroups(deps Deps) []*cobra.Command {
	return []*cobra.Command{
		conversationsGroup(deps), membersGroup(deps), messagesGroup(deps), threadsGroup(deps),
		reactionsGroup(deps), attemptsGroup(deps),
	}
}

// optBool is a tri-state flag: unset does not filter.
func optBool(cmd *cobra.Command, name string) *bool {
	if !cmd.Flags().Changed(name) {
		return nil
	}
	v, _ := cmd.Flags().GetBool(name)
	return &v
}
