package content

import (
	"github.com/spf13/cobra"

	"github.com/AndreiD108/slack-cli/internal/cli/command"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

const reactionFields = `
<conversation> and <ts> come from a message (messages history, threads
replies, or search). <name> is the emoji name without colons. Slack stores
some aliases under their canonical name (thumbsup is stored as +1); add and
remove accept either.
Reply: attempt_id, conversation, ts, name (the name Slack stored),
unchanged (true when the login's reaction was already in that state;
nothing changed).`

func reactionsGroup(deps Deps) *cobra.Command {
	g := command.Group("reactions", "Add or remove the login's emoji reactions",
		`Add or remove the login's own reaction on a message or reply. Read reactions
with messages get.`)
	g.AddCommand(reactionCmd(deps, true), reactionCmd(deps, false))
	return g
}

func reactionCmd(deps Deps, add bool) *cobra.Command {
	use, short, kind, path := "add", "Add the login's reaction to a message", "reaction_added", wire.PathReactionAdd
	if !add {
		use, short, kind, path = "remove", "Remove the login's reaction from a message", "reaction_removed", wire.PathReactionRemove
	}
	cmd := &cobra.Command{
		Use:   use + " <conversation> <ts> <name>",
		Short: short,
		Long:  short + "." + reactionFields + writesHelp,
		Args:  cobra.ExactArgs(3),
	}
	attempt := command.WriteFlags(cmd)
	command.Finite(cmd, kind, func(cmd *cobra.Command, args []string) (any, error) {
		id := command.AttemptOr(attempt)
		return command.Write[wire.ReactionWritten](cmd, deps.Daemon, path, id,
			wire.ReactionRequest{AttemptID: id, Conversation: args[0], TS: args[1], Name: args[2]})
	})
	return cmd
}
