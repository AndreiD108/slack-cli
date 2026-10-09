package personal

import (
	"github.com/spf13/cobra"

	"github.com/AndreiD108/slack-cli/internal/cli/command"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

func remindersGroup(deps Deps) *cobra.Command {
	g := command.Group("reminders", "List, set, complete, and delete the login's reminders",
		`Slack files every reminder in the Later list: a text reminder is an item of
type reminder with its own id; a reminder on a message is the saved message
with a due time. `+"`saved list`"+` shows both among the other Later items.`)
	g.AddCommand(remindersListCmd(deps), remindersAddCmd(deps), reminderTargetCmd(deps, true), reminderTargetCmd(deps, false))
	return g
}

func remindersListCmd(deps Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List reminders, newest first",
		Long: `List Later items with a due time, newest first: text reminders and messages
saved with a reminder.
  --state open|completed|archived   repeatable; default every state
Reply: items, next_cursor (present when more remain; pass it as --cursor
with the same filters), freshness of the saved resource.
Item fields: ` + itemFields + `.` + command.ReadsHelp,
		Args: cobra.NoArgs,
	}
	var q wire.SavedQuery
	cmd.Flags().StringArrayVar(&q.States, "state", nil, "open, completed, or archived; repeatable")
	command.ListFlags(cmd, &q.Limit, &q.Cursor, wire.DefaultDirectoryLimit)
	command.Finite(cmd, "reminders", func(cmd *cobra.Command, _ []string) (any, error) {
		for _, s := range q.States {
			if s != wire.SavedOpen && s != wire.SavedCompleted && s != wire.SavedArchived {
				return nil, command.UsageError(cmd, "--state "+s+" is not open, completed, or archived")
			}
		}
		return command.Fetch[wire.SavedList](cmd, deps.Daemon, wire.PathReminders, q.Values())
	})
	return cmd
}

func remindersAddCmd(deps Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "add --at <time> (--text <text> | --conversation <conversation> --ts <ts>)",
		Short: "Set a reminder",
		Long: `Set a reminder at --at (RFC 3339 or Unix seconds): with --text, a text
reminder; with --conversation and --ts, a reminder on that message, which
saves it to Later with the due time.
Reply: attempt_id, item (the Later item as Slack holds it; a text
reminder's id is the input to reminders complete/delete).
Item fields: ` + itemFields + `.` + command.WritesHelp + writesHelp,
		Args: cobra.NoArgs,
	}
	attempt := command.WriteFlags(cmd)
	var at, text, conversation, ts string
	cmd.Flags().StringVar(&at, "at", "", "when to remind: RFC 3339 or Unix seconds (required)")
	cmd.Flags().StringVar(&text, "text", "", "the reminder's text")
	cmd.Flags().StringVar(&conversation, "conversation", "", "conversation of the message to be reminded of")
	cmd.Flags().StringVar(&ts, "ts", "", "ts of the message to be reminded of")
	command.Finite(cmd, "saved_item", func(cmd *cobra.Command, _ []string) (any, error) {
		if at == "" {
			return nil, command.UsageError(cmd, "--at is required")
		}
		unix, err := parseAt(cmd, "at", at)
		if err != nil {
			return nil, err
		}
		message := conversation != "" || ts != ""
		switch {
		case message && text != "":
			return nil, command.UsageError(cmd, "pass --text, or --conversation with --ts, not both")
		case message && (conversation == "" || ts == ""):
			return nil, command.UsageError(cmd, "a message reminder needs both --conversation and --ts")
		case !message && text == "":
			return nil, command.UsageError(cmd, "pass --text, or --conversation with --ts")
		}
		if message {
			if ts, err = normTS(cmd, "--ts", ts); err != nil {
				return nil, err
			}
		}
		id := command.AttemptOr(attempt)
		return command.Write[wire.SavedWritten](cmd, deps.Daemon, wire.PathReminderAdd, id,
			wire.ReminderAddRequest{AttemptID: id, Text: text, AtUnix: unix, Conversation: conversation, TS: ts})
	})
	return cmd
}

func reminderTargetCmd(deps Deps, complete bool) *cobra.Command {
	use, short, kind, path := "complete", "Mark a text reminder completed", "saved_item", wire.PathReminderComplete
	long := `Mark the text reminder id completed (the id field of reminders list).
Reply: attempt_id, item (as Slack holds it after the write).
Item fields: ` + itemFields + `.`
	if !complete {
		use, short, kind, path = "delete", "Delete a text reminder", "saved_item_removed", wire.PathReminderDelete
		long = `Delete the text reminder id (the id field of reminders list). An unknown id
fails not_found and nothing is sent.
Reply: attempt_id, type (reminder), id.`
	}
	cmd := &cobra.Command{
		Use:   use + " <id>",
		Short: short,
		Long: long + `
A reminder on a message has no id: use saved complete or saved remove with
its conversation and ts.` + command.WritesHelp + writesHelp,
		Args: cobra.ExactArgs(1),
	}
	attempt := command.WriteFlags(cmd)
	command.Finite(cmd, kind, func(cmd *cobra.Command, args []string) (any, error) {
		id := command.AttemptOr(attempt)
		req := wire.ReminderTarget{AttemptID: id, ID: args[0]}
		if complete {
			return command.Write[wire.SavedWritten](cmd, deps.Daemon, path, id, req)
		}
		return command.Write[wire.SavedRemoved](cmd, deps.Daemon, path, id, req)
	})
	return cmd
}
