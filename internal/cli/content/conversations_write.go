package content

import (
	"github.com/spf13/cobra"

	"github.com/AndreiD108/slack-cli/internal/cli/command"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

func conversationOpenCmd(deps Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "open --member <member> [--member <member>...]",
		Short: "Open a DM or group DM and return its id",
		Long: `Open the DM with one member, or the group DM with several (up to 8 besides
the login); an existing one is returned, not duplicated. --member takes a
member id, handle, display name, real name, or email, matched exactly
(members resolve shows candidates). Naming only the login opens its self-DM.
Reply: attempt_id, conversation (id, input to messages send),
conversation_kind (dm or group_dm), members (ids, the login left out).` + writesHelp,
		Args: cobra.NoArgs,
	}
	attempt := command.WriteFlags(cmd)
	var members []string
	cmd.Flags().StringArrayVar(&members, "member", nil, "a member to include; repeat for a group DM")
	command.Finite(cmd, "conversation_opened", func(cmd *cobra.Command, _ []string) (any, error) {
		if len(members) == 0 {
			return nil, command.UsageError(cmd, "open needs at least one --member")
		}
		id := command.AttemptOr(attempt)
		return command.Write[wire.ConversationOpened](cmd, deps.Daemon, wire.PathConversationOpen, id,
			wire.ConversationOpenRequest{AttemptID: id, Members: members})
	})
	return cmd
}

func conversationMembershipCmd(deps Deps, join bool) *cobra.Command {
	use, short, kind, path := "join", "Join a channel", "conversation_joined", wire.PathConversationJoin
	long := `Join a public channel; Slack refuses private channels, which need an invite.`
	if !join {
		use, short, kind, path = "leave", "Leave a channel", "conversation_left", wire.PathConversationLeave
		long = `Leave a channel or private channel. Leaving a private channel cannot be
undone without an invite; its stored history stays readable.`
	}
	cmd := &cobra.Command{
		Use:   use + " <conversation>",
		Short: short,
		Long: long + `
Reply: attempt_id, conversation (id), member (whether the login is now a
member), unchanged (true when it already was / was not; nothing changed).` + writesHelp,
		Args: cobra.ExactArgs(1),
	}
	attempt := command.WriteFlags(cmd)
	command.Finite(cmd, kind, func(cmd *cobra.Command, args []string) (any, error) {
		id := command.AttemptOr(attempt)
		return command.Write[wire.MembershipChanged](cmd, deps.Daemon, path, id, wire.ConversationTarget{AttemptID: id, Conversation: args[0]})
	})
	return cmd
}
