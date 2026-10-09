package content

import (
	"net/url"

	"github.com/spf13/cobra"

	"github.com/AndreiD108/slack-cli/internal/cli/command"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

const conversationFields = `

Conversation fields: id (input to messages history, threads replies,
messages get, conversations get, messages send, search --channel, and
watch --conversation), name (empty for DMs), kind (channel,
private, dm, group_dm), joined, archived, topic, purpose, member_count,
external (shared with another organization), created, monitoring (true when
its messages are searched only by search --monitoring; see conversations
monitoring), monitoring_override (on or off when set by conversations
monitoring; absent under auto), and for DMs and group DMs members [{id,
name}] (ids feed members get). Until sync reads a group DM's members, they
come from its name: id is empty for a handle the archive does not know.`

func conversationsGroup(deps Deps) *cobra.Command {
	g := command.Group("conversations", "List, inspect, and resolve conversations; open, join, and leave",
		`Channels, private channels, DMs, and group DMs the archive knows: every
conversation the login is in, plus public channels it is not in. Reads (get,
messages history and get, threads replies) take conversation ids; turn a
name into an id with `+"`conversations resolve`"+`. Writes, search, and watch
also accept an exact name. open, join, and leave change Slack and need the
consent code.`)
	g.AddCommand(conversationsListCmd(deps), conversationsGetCmd(deps), conversationsResolveCmd(deps),
		conversationsMonitoringCmd(deps),
		conversationOpenCmd(deps), conversationMembershipCmd(deps, true), conversationMembershipCmd(deps, false))
	return g
}

func conversationsMonitoringCmd(deps Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "monitoring <conversation> on|off|auto",
		Short: "Set whether a conversation is searched only by search --monitoring",
		Long: `Set the conversation's monitoring tier choice. A monitoring conversation
(alert feeds, deploy and CI notifications) is left out of search by default
and searched by search --monitoring, keyword-only. Under auto the archive
decides from the stored messages: nearly all of them (95% of at least 100)
are bot posts. on and off override that; auto returns the decision to the
rule. The setting is local to this machine's archive, changes nothing in
Slack, and needs no consent code. The index moves the conversation's
chunks on its next pass; search reflects it within a minute.
<conversation> is an id or exact name. Reply: the conversations get reply;
read monitoring and monitoring_override from conversation.` + conversationFields + command.ReadsHelp,
		Args: cobra.ExactArgs(2),
	}
	command.Finite(cmd, "conversation", func(cmd *cobra.Command, args []string) (any, error) {
		mode := args[1]
		if mode != wire.MonitoringOn && mode != wire.MonitoringOff && mode != wire.MonitoringAuto {
			return nil, command.UsageError(cmd, mode+" is not on, off, or auto")
		}
		return command.Post[wire.ConversationReply](cmd, deps.Daemon, wire.PathConversationMonitoring,
			url.Values{"id": {args[0]}, "mode": {mode}})
	})
	return cmd
}

func conversationsListCmd(deps Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List conversations, sorted by name",
		Long: `List conversations sorted by name (DMs, which have no name, first). Archived
conversations are included and marked archived unless --archived=false.
Filters combine:
  --kind channel|private|dm|group_dm   repeatable
  --joined / --unjoined                only those the login is in / not in
  --archived, --archived=false         only archived / only active
  --name-contains TEXT                 case-insensitive part of the name
Reply: items, next_cursor (present when more remain; pass it as --cursor
with the same filters), freshness of the conversations directory.` + conversationFields + command.ReadsHelp,
		Args: cobra.NoArgs,
	}
	var q wire.ConversationsQuery
	var unjoined bool
	cmd.Flags().StringSliceVar(&q.Kinds, "kind", nil, "channel, private, dm, or group_dm; repeatable")
	cmd.Flags().Bool("joined", false, "only conversations the login is in")
	cmd.Flags().BoolVar(&unjoined, "unjoined", false, "only public channels the login is not in")
	cmd.Flags().Bool("archived", false, "only archived conversations; --archived=false for only active ones")
	cmd.Flags().StringVar(&q.NameContains, "name-contains", "", "part of the name, case-insensitive")
	command.ListFlags(cmd, &q.Limit, &q.Cursor, wire.DefaultDirectoryLimit)
	cmd.MarkFlagsMutuallyExclusive("joined", "unjoined")
	command.Finite(cmd, "conversations", func(cmd *cobra.Command, _ []string) (any, error) {
		q.Joined, q.Archived = optBool(cmd, "joined"), optBool(cmd, "archived")
		if unjoined {
			no := false
			q.Joined = &no
		}
		for _, k := range q.Kinds {
			if k != wire.KindChannel && k != wire.KindPrivate && k != wire.KindDM && k != wire.KindGroupDM {
				return nil, command.UsageError(cmd, "--kind "+k+" is not channel, private, dm, or group_dm")
			}
		}
		return command.Fetch[wire.ConversationList](cmd, deps.Daemon, wire.PathConversations, q.Values())
	})
	return cmd
}

func conversationsGetCmd(deps Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "get <conversation-id>",
		Short: "Show one conversation and how fresh its history is",
		Long: `Show one conversation by id. Reply: conversation; last_read (the login's
read marker: messages at or before it are read; absent when unknown); and
freshness for the conversations directory and for the conversation's
history (how far back it is stored and whether it is current). Read this
freshness before trusting an empty history or search. An unknown id fails
not_found; find ids with ` + "`slack-cli conversations resolve <name>`." + conversationFields + command.ReadsHelp,
		Args: cobra.ExactArgs(1),
	}
	command.Finite(cmd, "conversation", func(cmd *cobra.Command, args []string) (any, error) {
		return command.Fetch[wire.ConversationReply](cmd, deps.Daemon, wire.PathConversationGet, url.Values{"id": {args[0]}})
	})
	return cmd
}

func conversationsResolveCmd(deps Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "resolve <name|#name|@member|id>",
		Short: "Find conversations by exact name, id, or DM member",
		Long: `Find every conversation the argument names exactly; never a best guess.
  #name or name   channels and group DMs with that name (case-insensitive)
  id              the conversation with that id
  @member         DMs with each member whose handle, display name, real
                  name, email, or id is exactly member
Reply: query, matches (each conversation with matched_on: name, id, or dm),
freshness. Several matches mean the name is ambiguous: pick by id, kind,
archived, or members, never by position. No match fails not_found.` + conversationFields + command.ReadsHelp,
		Args: cobra.ExactArgs(1),
	}
	command.Finite(cmd, "conversation_matches", func(cmd *cobra.Command, args []string) (any, error) {
		return command.Fetch[wire.ConversationMatches](cmd, deps.Daemon, wire.PathConversationResolve, url.Values{"q": {args[0]}})
	})
	return cmd
}
