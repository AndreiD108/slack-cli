package content

import (
	"github.com/spf13/cobra"

	"github.com/AndreiD108/slack-cli/internal/cli/command"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

func messagesListCmd(deps Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use: "list", Short: "Enumerate matching stored messages and replies, newest first",
		Long: `Enumerate undeleted stored messages across all conversations, including
unjoined, monitoring, archived, and retained left-private conversations.
Replies use their own timestamps; parents are not expanded and broadcast
replies appear once. Unlike search, this has no relevance scores or cuts.
  --user             author id or exact stored name; repeatable alternatives
  --type             channel, private, dm, group_dm; repeatable alternatives
  --joined/--unjoined current stored membership of this login, not at post time
  --since/--until     inclusive Slack ts, RFC 3339, or YYYY-MM-DD (UTC;
                     --until covers the whole day)
  --contains         literal text in any case, in text or attachment titles,
                     text, and fields; &, <, > also match Slack's escapes
Different filters intersect. --contains returns every match in order;
search ranks and trims. An ambiguous author name requires an id.
Reply: items in newest-first order;
next_cursor when more remain (pass with the same login and filters; limit
and --full may change); freshness for each hydrating result conversation,
plus one summary of the other hydrating conversations in scope (count names
how many). Pending replies add thread freshness.
This enumerates the archive, not all Slack history: an empty result does
not prove complete upstream coverage. Pages traverse current stored state,
not a frozen snapshot. For one conversation use messages history; for
relevant passages use search.` + messageFields + command.ReadsHelp,
		Args: cobra.NoArgs,
	}
	var q wire.MessagesQuery
	var since, until string
	var unjoined bool
	cmd.Flags().StringSliceVar(&q.Users, "user", nil, "author id or exact name; repeatable")
	cmd.Flags().StringSliceVar(&q.Types, "type", nil, "channel, private, dm, or group_dm; repeatable")
	cmd.Flags().Bool("joined", false, "only conversations this login is currently in")
	cmd.Flags().BoolVar(&unjoined, "unjoined", false, "only conversations this login is currently not in")
	cmd.MarkFlagsMutuallyExclusive("joined", "unjoined")
	cmd.Flags().StringVar(&since, "since", "", "oldest message: Slack ts, RFC 3339, or YYYY-MM-DD")
	cmd.Flags().StringVar(&until, "until", "", "newest message: Slack ts, RFC 3339, or YYYY-MM-DD")
	cmd.Flags().StringVar(&q.Contains, "contains", "", "literal text to match, any case")
	command.ListFlags(cmd, &q.Limit, &q.Cursor, wire.DefaultHistoryLimit)
	full := command.AcceptFull(cmd)
	command.Finite(cmd, "messages", func(cmd *cobra.Command, _ []string) (any, error) {
		q.Joined, q.Full = optBool(cmd, "joined"), *full
		if unjoined {
			no := false
			q.Joined = &no
		}
		if err := emptyContains(cmd, q.Contains); err != nil {
			return nil, err
		}
		var err error
		if q.Since, err = command.ParseTime(cmd, "since", since, false); err != nil {
			return nil, err
		}
		if q.Until, err = command.ParseTime(cmd, "until", until, true); err != nil {
			return nil, err
		}
		if _, err = wire.ParseMessagesQuery(q.Values()); err != nil {
			return nil, err
		}
		return command.Fetch[wire.MessageList](cmd, deps.Daemon, wire.PathMessagesList, q.Values())
	})
	return cmd
}

func emptyContains(cmd *cobra.Command, contains string) error {
	if cmd.Flags().Changed("contains") && contains == "" {
		return command.UsageError(cmd, "--contains is empty; pass the text to match")
	}
	return nil
}
