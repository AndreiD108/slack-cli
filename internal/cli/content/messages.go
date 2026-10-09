package content

import (
	"github.com/spf13/cobra"

	"github.com/AndreiD108/slack-cli/internal/cli/command"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

const messageFields = `

Message fields: conversation, ts (with conversation, input to messages get
and reactions add; a top-level message's ts is the thread_ts that messages
reply takes), thread_ts (on thread parents and replies; input to threads
replies and messages reply),
reply_count, latest_reply, author {id, name} (id feeds members get; B...
ids are bots), subtype, text (Slack mrkdwn; a bot message with no text
shows the text of its layout blocks), deleted, edited_ts, mentions
[{type: user|channel|usergroup|broadcast, id, name}], links [{url, label}],
files [{id, name, mimetype, size}] (metadata only; id feeds files
download), reactions [{name, count}], attachments, permalink.
attachments [{kind, title, url, text, fields [{label, value}], footer,
service, author, conversation, ts}]: the content of each Slack attachment
without its layout. kind card: a bot's or integration's card (alerts,
notifications); link: Slack's unfurl of a URL in the text (service names
the site); quote: a quoted Slack message (author, conversation, ts: input
to messages get); app: an app's unfurl (service names the app).` + command.FullHelp

func messagesGroup(deps Deps) *cobra.Command {
	g := command.Group("messages", "Read stored messages; send, reply, edit, delete",
		`Read messages from the archive by conversation id (from `+"`conversations resolve`"+`).
Thread replies are read with `+"`threads replies`"+`. send, reply, edit, and delete
change Slack and need the consent code.`)
	g.AddCommand(historyCmd(deps), messageGetCmd(deps),
		messageSendCmd(deps), messageReplyCmd(deps), messageEditCmd(deps), messageDeleteCmd(deps))
	return g
}

func historyCmd(deps Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "history <conversation-id>",
		Short: "List a conversation's messages, newest first",
		Long: `List a conversation's top-level messages, newest first: plain messages,
thread parents (reply_count > 0; read replies with threads replies), and
replies also sent to the channel. Deleted messages are left out.
  --since, --until   inclusive bounds: a Slack ts, RFC 3339, or a date
                     (YYYY-MM-DD, UTC; --until covers the whole day)
Reply: items, next_cursor (older messages remain; pass it as --cursor with
the same arguments), freshness of the conversation's history. An empty or
short page in a scope that is not current, or with older_remaining true
and --since before oldest_ts, may mean "not stored yet", not "none".` + messageFields + command.ReadsHelp,
		Args: cobra.ExactArgs(1),
	}
	var q wire.HistoryQuery
	var since, until string
	cmd.Flags().StringVar(&since, "since", "", "oldest message to include: Slack ts, RFC 3339, or YYYY-MM-DD")
	cmd.Flags().StringVar(&until, "until", "", "newest message to include: Slack ts, RFC 3339, or YYYY-MM-DD")
	command.ListFlags(cmd, &q.Limit, &q.Cursor, wire.DefaultHistoryLimit)
	full := command.AcceptFull(cmd)
	command.Finite(cmd, "messages", func(cmd *cobra.Command, args []string) (any, error) {
		var err error
		q.Conversation, q.Full = args[0], *full
		if q.Since, err = command.ParseTime(cmd, "since", since, false); err != nil {
			return nil, err
		}
		if q.Until, err = command.ParseTime(cmd, "until", until, true); err != nil {
			return nil, err
		}
		return command.Fetch[wire.MessageList](cmd, deps.Daemon, wire.PathMessagesHistory, q.Values())
	})
	return cmd
}

func messageGetCmd(deps Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "get <conversation-id> <ts>",
		Short: "Show one message or reply",
		Long: `Show one message or thread reply by conversation id and ts. A deleted message
comes back with deleted true and no content. Reply: message, freshness of the
conversation's history. An unknown ts fails not_found.` + messageFields + command.ReadsHelp,
		Args: cobra.ExactArgs(2),
	}
	full := command.AcceptFull(cmd)
	command.Finite(cmd, "message", func(cmd *cobra.Command, args []string) (any, error) {
		q := wire.MessageQuery{Conversation: args[0], TS: args[1], Full: *full}
		return command.Fetch[wire.MessageReply](cmd, deps.Daemon, wire.PathMessageGet, q.Values())
	})
	return cmd
}

func threadsGroup(deps Deps) *cobra.Command {
	g := command.Group("threads", "Read stored threads",
		`Read a thread's replies from the archive by conversation id and the parent's
thread_ts (from messages history).`)
	g.AddCommand(repliesCmd(deps))
	return g
}

func repliesCmd(deps Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "replies <conversation-id> <thread_ts>",
		Short: "List a thread: parent first, then replies oldest first",
		Long: `List a thread: the parent message first, then its replies oldest first.
thread_ts is the parent's ts; a reply's ts selects its whole thread. Later
pages (--cursor) hold replies only. Deleted replies are left out; a deleted
parent comes back with deleted true. Reply: items, next_cursor (newer
replies remain), last_read (the login's read marker in the thread: replies
at or before it are read; absent when unknown), freshness of the thread
(replies_pending: Slack has replies not stored yet).` + messageFields + command.ReadsHelp,
		Args: cobra.ExactArgs(2),
	}
	var q wire.RepliesQuery
	command.ListFlags(cmd, &q.Limit, &q.Cursor, wire.DefaultRepliesLimit)
	full := command.AcceptFull(cmd)
	command.Finite(cmd, "messages", func(cmd *cobra.Command, args []string) (any, error) {
		q.Conversation, q.ThreadTS, q.Full = args[0], args[1], *full
		return command.Fetch[wire.MessageList](cmd, deps.Daemon, wire.PathThreadReplies, q.Values())
	})
	return cmd
}
