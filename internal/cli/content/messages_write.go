package content

import (
	"github.com/spf13/cobra"

	"github.com/AndreiD108/slack-cli/internal/cli/command"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

const messageWrittenFields = `

Reply: attempt_id, conversation (id), ts (the message's; with conversation,
input to messages get, messages edit, messages delete, reactions add, and as
thread_ts to messages reply), thread_ts (replies only), broadcast, edited_ts
(edits only), files (uploaded file ids, input to files download).`

const filesHelp = `
--file <path> (repeatable) uploads files and shares them in one message;
--text becomes its caption. --file-title (repeatable) titles the file at the
same position. Not with --blocks or --broadcast: Slack shares uploads with
text only. Each file must be at most the daemon's cap (default 100 MB).
The write takes longer with files: about 1 s per 256 KiB is allowed.`

func messageSendCmd(deps Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "send <conversation> [--text <text>] [--blocks <file|->] [--file <path>]...",
		Short: "Post a message to a conversation",
		Long: `Post a top-level message as the login. Reply in a thread with messages reply.
Pass --text, --blocks, or both; with blocks, text is the notification
fallback. Slack spaces posts about one per second per conversation; the
daemon paces every request of a login.` + filesHelp + messageWrittenFields + writesHelp,
		Args: cobra.ExactArgs(1),
	}
	attempt := command.WriteFlags(cmd)
	var text, blocks string
	contentFlags(cmd, &text, &blocks)
	up := uploadFlags(cmd)
	command.Finite(cmd, "message_sent", func(cmd *cobra.Command, args []string) (any, error) {
		b, err := readBlocks(cmd, blocks)
		if err != nil {
			return nil, err
		}
		paths, size, err := up.resolve(len(b) > 0, false)
		if err != nil {
			return nil, err
		}
		id := command.AttemptOr(attempt)
		return command.WriteWithin[wire.MessageWritten](cmd, deps.Daemon, wire.PathMessageSend, id, wire.MessageSendRequest{
			AttemptID: id, Conversation: args[0], Text: text, Blocks: b, Files: paths, FileTitles: up.titles,
		}, command.WriteTimeout+uploadWait(size))
	})
	return cmd
}

func messageReplyCmd(deps Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "reply <conversation> <thread_ts> [--text <text>] [--blocks <file|->] [--file <path>]... [--broadcast]",
		Short: "Reply in a thread",
		Long: `Post a reply in the thread whose parent has ts thread_ts (a message's ts
from messages history; replying to a message without replies starts its
thread). --broadcast also shows the reply in the conversation.` + filesHelp + messageWrittenFields + writesHelp,
		Args: cobra.ExactArgs(2),
	}
	attempt := command.WriteFlags(cmd)
	var text, blocks string
	var broadcast bool
	contentFlags(cmd, &text, &blocks)
	cmd.Flags().BoolVar(&broadcast, "broadcast", false, "also send the reply to the conversation")
	up := uploadFlags(cmd)
	command.Finite(cmd, "reply_sent", func(cmd *cobra.Command, args []string) (any, error) {
		b, err := readBlocks(cmd, blocks)
		if err != nil {
			return nil, err
		}
		paths, size, err := up.resolve(len(b) > 0, broadcast)
		if err != nil {
			return nil, err
		}
		id := command.AttemptOr(attempt)
		return command.WriteWithin[wire.MessageWritten](cmd, deps.Daemon, wire.PathMessageReply, id, wire.MessageSendRequest{
			AttemptID: id, Conversation: args[0], ThreadTS: args[1], Broadcast: broadcast, Text: text, Blocks: b,
			Files: paths, FileTitles: up.titles,
		}, command.WriteTimeout+uploadWait(size))
	})
	return cmd
}

func messageEditCmd(deps Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "edit <conversation> <ts> [--text <text>] [--blocks <file|->]",
		Short: "Replace the text of one of the login's messages",
		Long: `Replace a message's text and blocks. Only the login's own messages can be
edited; Slack refuses others with class remote. The new content replaces the
old completely: pass --blocks again to keep blocks.` + messageWrittenFields + writesHelp,
		Args: cobra.ExactArgs(2),
	}
	attempt := command.WriteFlags(cmd)
	var text, blocks string
	contentFlags(cmd, &text, &blocks)
	command.Finite(cmd, "message_edited", func(cmd *cobra.Command, args []string) (any, error) {
		b, err := readBlocks(cmd, blocks)
		if err != nil {
			return nil, err
		}
		id := command.AttemptOr(attempt)
		return command.Write[wire.MessageWritten](cmd, deps.Daemon, wire.PathMessageEdit, id,
			wire.MessageEditRequest{AttemptID: id, Conversation: args[0], TS: args[1], Text: text, Blocks: b})
	})
	return cmd
}

func messageDeleteCmd(deps Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "delete <conversation> <ts>",
		Short: "Delete one of the login's messages or replies",
		Long: `Delete a message or thread reply. There is no undo. Deleting a thread parent
leaves its replies; Slack shows a placeholder. Reply: attempt_id,
conversation, ts.` + writesHelp,
		Args: cobra.ExactArgs(2),
	}
	attempt := command.WriteFlags(cmd)
	command.Finite(cmd, "message_deleted", func(cmd *cobra.Command, args []string) (any, error) {
		id := command.AttemptOr(attempt)
		return command.Write[wire.MessageDeleted](cmd, deps.Daemon, wire.PathMessageDelete, id,
			wire.MessageTarget{AttemptID: id, Conversation: args[0], TS: args[1]})
	})
	return cmd
}
