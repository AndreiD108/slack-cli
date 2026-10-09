package personal

import (
	"github.com/spf13/cobra"

	"github.com/AndreiD108/slack-cli/internal/cli/command"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

func savedGroup(deps Deps) *cobra.Command {
	g := command.Group("saved", "List and change the login's saved items (Slack's Later list)",
		`Slack's Later list: saved messages and reminders. A saved message is named by
its conversation and ts; reminders have their own group, `+"`slack-cli reminders`"+`.`)
	g.AddCommand(savedListCmd(deps), savedAddCmd(deps), savedTargetCmd(deps, true), savedTargetCmd(deps, false))
	return g
}

func savedListCmd(deps Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List saved items, newest first",
		Long: `List the Later list newest first: saved messages and reminders. Filters
combine:
  --state open|completed|archived   repeatable; default every state
  --conversation <conversation>     only messages saved from it (id, name,
                                    #name, or @member)
Reply: items, next_cursor (present when more remain; pass it as --cursor
with the same filters), freshness of the saved resource.
Item fields: ` + itemFields + `.` + command.ReadsHelp,
		Args: cobra.NoArgs,
	}
	var q wire.SavedQuery
	cmd.Flags().StringArrayVar(&q.States, "state", nil, "open, completed, or archived; repeatable")
	cmd.Flags().StringVar(&q.Conversation, "conversation", "", "only messages saved from this conversation")
	command.ListFlags(cmd, &q.Limit, &q.Cursor, wire.DefaultDirectoryLimit)
	command.Finite(cmd, "saved_items", func(cmd *cobra.Command, _ []string) (any, error) {
		for _, s := range q.States {
			if s != wire.SavedOpen && s != wire.SavedCompleted && s != wire.SavedArchived {
				return nil, command.UsageError(cmd, "--state "+s+" is not open, completed, or archived")
			}
		}
		return command.Fetch[wire.SavedList](cmd, deps.Daemon, wire.PathSaved, q.Values())
	})
	return cmd
}

func savedAddCmd(deps Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "add <conversation> <ts> [--due <time>]",
		Short: "Save a message to Later",
		Long: `Save the message ts of conversation to the Later list; --due also sets a
reminder on it (RFC 3339 or Unix seconds). Saving a saved message again
returns it unchanged.
Reply: attempt_id, item (as Slack holds it after the write).
Item fields: ` + itemFields + `.` + command.WritesHelp + writesHelp,
		Args: cobra.ExactArgs(2),
	}
	attempt := command.WriteFlags(cmd)
	var due string
	cmd.Flags().StringVar(&due, "due", "", "reminder time: RFC 3339 or Unix seconds")
	command.Finite(cmd, "saved_item", func(cmd *cobra.Command, args []string) (any, error) {
		ts, err := normTS(cmd, "ts", args[1])
		if err != nil {
			return nil, err
		}
		var at int64
		if due != "" {
			if at, err = parseAt(cmd, "due", due); err != nil {
				return nil, err
			}
		}
		id := command.AttemptOr(attempt)
		return command.Write[wire.SavedWritten](cmd, deps.Daemon, wire.PathSavedAdd, id,
			wire.SavedAddRequest{AttemptID: id, Conversation: args[0], TS: ts, DueUnix: at})
	})
	return cmd
}

func savedTargetCmd(deps Deps, complete bool) *cobra.Command {
	use, short, kind, path := "complete", "Mark a saved message completed", "saved_item", wire.PathSavedComplete
	long := `Mark the saved message ts of conversation completed; it stays in the Later
list with state completed.
Reply: attempt_id, item (as Slack holds it after the write).
Item fields: ` + itemFields + `.`
	if !complete {
		use, short, kind, path = "remove", "Remove a message from Later", "saved_item_removed", wire.PathSavedRemove
		long = `Remove the saved message ts of conversation from the Later list, in any
state. A message that is not saved fails not_found and nothing is sent.
Reply: attempt_id, type (message), conversation, ts.`
	}
	cmd := &cobra.Command{
		Use:   use + " <conversation> <ts>",
		Short: short,
		Long:  long + command.WritesHelp + writesHelp,
		Args:  cobra.ExactArgs(2),
	}
	attempt := command.WriteFlags(cmd)
	command.Finite(cmd, kind, func(cmd *cobra.Command, args []string) (any, error) {
		ts, err := normTS(cmd, "ts", args[1])
		if err != nil {
			return nil, err
		}
		id := command.AttemptOr(attempt)
		req := wire.SavedTarget{AttemptID: id, Conversation: args[0], TS: ts}
		if complete {
			return command.Write[wire.SavedWritten](cmd, deps.Daemon, path, id, req)
		}
		return command.Write[wire.SavedRemoved](cmd, deps.Daemon, path, id, req)
	})
	return cmd
}
