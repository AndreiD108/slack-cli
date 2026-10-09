package content

import (
	"net/url"

	"github.com/spf13/cobra"

	"github.com/AndreiD108/slack-cli/internal/cli/command"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

const memberFields = `

Member fields: id (input to members get, conversations open --member, and
search --user and --dm; matches author.id and mention ids in messages;
<@id> in message text mentions the member), handle, display_name, real_name, email, title, timezone
(IANA), deleted (deactivated), bot.`

func membersGroup(deps Deps) *cobra.Command {
	g := command.Group("members", "List, inspect, and resolve workspace members in the archive",
		`Workspace members, bots, and deactivated accounts the archive knows. Commands
take member ids; turn a handle, name, or email into an id with `+"`members resolve`"+`.`)
	g.AddCommand(membersListCmd(deps), membersGetCmd(deps), membersResolveCmd(deps))
	return g
}

func membersListCmd(deps Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List members, sorted by handle",
		Long: `List members sorted by handle. Deactivated accounts and bots are included and
marked unless filtered. Filters combine:
  --name-contains TEXT          case-insensitive part of the handle, display
                                name, or real name
  --deleted, --deleted=false    only deactivated / only active accounts
  --bot, --bot=false            only bots / only people
Reply: items, next_cursor (present when more remain; pass it as --cursor
with the same filters), freshness of the members directory.` + memberFields + command.ReadsHelp,
		Args: cobra.NoArgs,
	}
	var q wire.MembersQuery
	cmd.Flags().StringVar(&q.NameContains, "name-contains", "", "part of the handle, display name, or real name")
	cmd.Flags().Bool("deleted", false, "only deactivated accounts; --deleted=false for only active ones")
	cmd.Flags().Bool("bot", false, "only bots; --bot=false for only people")
	command.ListFlags(cmd, &q.Limit, &q.Cursor, wire.DefaultDirectoryLimit)
	command.Finite(cmd, "members", func(cmd *cobra.Command, _ []string) (any, error) {
		q.Deleted, q.Bot = optBool(cmd, "deleted"), optBool(cmd, "bot")
		return command.Fetch[wire.MemberList](cmd, deps.Daemon, wire.PathMembers, q.Values())
	})
	return cmd
}

func membersGetCmd(deps Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "get <member-id>",
		Short: "Show one member",
		Long: `Show one member by id (U... or W...). An unknown id fails not_found; find ids
with ` + "`slack-cli members resolve <handle|name|email>`." + memberFields + command.ReadsHelp,
		Args: cobra.ExactArgs(1),
	}
	command.Finite(cmd, "member", func(cmd *cobra.Command, args []string) (any, error) {
		return command.Fetch[wire.MemberReply](cmd, deps.Daemon, wire.PathMemberGet, url.Values{"id": {args[0]}})
	})
	return cmd
}

func membersResolveCmd(deps Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "resolve <handle|display name|real name|email|id>",
		Short: "Find members by exact handle, name, email, or id",
		Long: `Find every member whose handle, display name, real name, email, or id equals
the argument (case-insensitive, one leading @ ignored); never a best guess.
Reply: query, matches (each member with matched_on: the fields that
matched), freshness. Several matches mean the name is ambiguous: pick by id,
email, or deleted, never by position. No match fails not_found.` + memberFields + command.ReadsHelp,
		Args: cobra.ExactArgs(1),
	}
	command.Finite(cmd, "member_matches", func(cmd *cobra.Command, args []string) (any, error) {
		return command.Fetch[wire.MemberMatches](cmd, deps.Daemon, wire.PathMemberResolve, url.Values{"q": {args[0]}})
	})
	return cmd
}
