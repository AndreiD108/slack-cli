package content

import (
	"fmt"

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
Thread replies are read with `+"`threads replies`"+`; around shows a message with its
neighbours. send, reply, edit, and delete
change Slack and need the consent code.`)
	g.AddCommand(messagesListCmd(deps), historyCmd(deps), messageGetCmd(deps), aroundCmd(deps),
		messageSendCmd(deps), messageReplyCmd(deps), messageEditCmd(deps), messageDeleteCmd(deps))
	return g
}

func historyCmd(deps Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "history <conversation-id|slack-url>",
		Short: "List a conversation's messages, newest first",
		Long: `List a conversation's top-level messages, newest first: plain messages,
thread parents (reply_count > 0; read replies with threads replies), and
replies also sent to the channel. Deleted messages are left out. A message
URL selects its conversation, not a date bound; use --since and --until.
  --since, --until   inclusive bounds: a Slack ts, RFC 3339, or a date
                     (YYYY-MM-DD, UTC; --until covers the whole day)
  --replies          also list thread replies whose own ts is in the
                     bounds, interleaved by ts; a reply carries thread_ts.
                     Use it to read a period of a conversation, such as a
                     week of a DM. It lists stored replies only.
  --contains         literal text in any case, in text or attachment titles,
                     text, and fields; &, <, > also match Slack's escapes.
                     Every match in order; search ranks and trims.
Reply: items, next_cursor (older messages remain; pass it as --cursor with
the same arguments), freshness: the conversation's history while it
hydrates, and with --replies a thread block (thread_ts, replies_pending
true) per thread on the page whose newer replies are not stored yet.` + urlHelp + messageFields + command.ReadsHelp,
		Args: cobra.ExactArgs(1),
	}
	var q wire.HistoryQuery
	var since, until string
	cmd.Flags().StringVar(&since, "since", "", "oldest message to include: Slack ts, RFC 3339, or YYYY-MM-DD")
	cmd.Flags().StringVar(&until, "until", "", "newest message to include: Slack ts, RFC 3339, or YYYY-MM-DD")
	cmd.Flags().BoolVar(&q.Replies, "replies", false, "also list thread replies posted within the bounds")
	cmd.Flags().StringVar(&q.Contains, "contains", "", "literal text to match, any case")
	command.ListFlags(cmd, &q.Limit, &q.Cursor, wire.DefaultHistoryLimit)
	full := command.AcceptFull(cmd)
	command.Finite(cmd, "messages", func(cmd *cobra.Command, args []string) (any, error) {
		if err := emptyContains(cmd, q.Contains); err != nil {
			return nil, err
		}
		ref, err := readReference(cmd, args, true, false)
		if err != nil {
			return nil, err
		}
		q.Conversation, q.Reference, q.Full = ref.Conversation, ref.Identity, *full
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
		Use:   "get <conversation-id> <ts> | get <slack-url>",
		Short: "Show one message or reply",
		Long: `Show one message or thread reply by conversation id and ts. A deleted message
comes back with deleted true and no content. Reply: message, freshness.
An unknown ts fails not_found. A message URL selects
the linked message, even when its thread_ts names a different parent.` + urlHelp + messageFields + command.ReadsHelp,
		Args: cobra.RangeArgs(1, 2),
	}
	full := command.AcceptFull(cmd)
	command.Finite(cmd, "message", func(cmd *cobra.Command, args []string) (any, error) {
		ref, err := readReference(cmd, args, false, false)
		if err != nil {
			return nil, err
		}
		q := wire.MessageQuery{Conversation: ref.Conversation, TS: ref.TS, Reference: ref.Identity, Full: *full}
		return command.Fetch[wire.MessageReply](cmd, deps.Daemon, wire.PathMessageGet, q.Values())
	})
	return cmd
}

func aroundCmd(deps Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "around <conversation-id> <ts> | around <slack-url>",
		Short: "Show a message with its nearest neighbours, oldest first",
		Long: `Show the message at ts with its nearest stored neighbours, oldest first. Use
it after a search hit to read what came just before and after; for a whole
thread use threads replies. When ts is a thread reply, the neighbours come
from its thread (the parent is the oldest one); otherwise from the
conversation's top-level messages, as messages history lists them. Deleted
messages are left out. A message URL keeps the linked message as the
anchor, even when its thread_ts names a different parent.
  --before, --after   neighbours on each side, 0 to 100
Reply: container (thread or top_level), thread_ts (when thread), before and
after (neighbours found; fewer than asked means the stored edge), items (the
message asked for has anchor true), freshness of the conversation's history,
or of the thread when container is thread (replies_pending: Slack has
replies not stored yet). A ts not stored, or deleted, fails not_found.` + urlHelp + messageFields + command.ReadsHelp,
		Args: cobra.RangeArgs(1, 2),
	}
	var q wire.AroundQuery
	cmd.Flags().IntVar(&q.Before, "before", wire.DefaultAroundCount, "older neighbours to show")
	cmd.Flags().IntVar(&q.After, "after", wire.DefaultAroundCount, "newer neighbours to show")
	cmd.PreRunE = func(cmd *cobra.Command, _ []string) error {
		for _, f := range []struct {
			name string
			n    int
		}{{"before", q.Before}, {"after", q.After}} {
			if f.n < 0 || f.n > wire.MaxAroundCount {
				return command.UsageError(cmd, fmt.Sprintf("--%s %d is not from 0 to %d", f.name, f.n, wire.MaxAroundCount))
			}
		}
		return nil
	}
	full := command.AcceptFull(cmd)
	command.Finite(cmd, "messages_around", func(cmd *cobra.Command, args []string) (any, error) {
		ref, err := readReference(cmd, args, false, false)
		if err != nil {
			return nil, err
		}
		q.Conversation, q.TS, q.Reference, q.Full = ref.Conversation, ref.TS, ref.Identity, *full
		return command.Fetch[wire.AroundReply](cmd, deps.Daemon, wire.PathMessagesAround, q.Values())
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
		Use:   "replies <conversation-id> <thread_ts> | replies <slack-url>",
		Short: "List a thread: parent first, then replies oldest first",
		Long: `List a thread: the parent message first, then its replies oldest first.
thread_ts is the parent's ts; a reply's ts selects its whole thread. A URL
uses its explicit thread reference, or resolves its linked stored message
to the parent. A channel-only URL is insufficient. Later
pages (--cursor) hold replies only. Deleted replies are left out; a deleted
parent comes back with deleted true. Reply: items, next_cursor (newer
replies remain), last_read (the login's read marker in the thread: replies
at or before it are read; absent when unknown), freshness of the thread
(replies_pending: Slack has replies not stored yet).` + urlHelp + messageFields + command.ReadsHelp,
		Args: cobra.RangeArgs(1, 2),
	}
	var q wire.RepliesQuery
	command.ListFlags(cmd, &q.Limit, &q.Cursor, wire.DefaultRepliesLimit)
	full := command.AcceptFull(cmd)
	command.Finite(cmd, "messages", func(cmd *cobra.Command, args []string) (any, error) {
		ref, err := readReference(cmd, args, false, true)
		if err != nil {
			return nil, err
		}
		q.Conversation, q.ThreadTS, q.Reference, q.Full = ref.Conversation, ref.ThreadTS, ref.Identity, *full
		return command.Fetch[wire.MessageList](cmd, deps.Daemon, wire.PathThreadReplies, q.Values())
	})
	return cmd
}
