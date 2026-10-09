package personal

import (
	"github.com/spf13/cobra"

	"github.com/AndreiD108/slack-cli/internal/cli/command"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

func readGroup(deps Deps) *cobra.Command {
	g := command.Group("read", "Mark conversations and threads read or unread",
		`Move the login's read markers, as Slack's client does. Current markers are
the last_read field of `+"`conversations get`"+` and `+"`threads replies`"+`;
they are not watchable.`)
	g.AddCommand(markCmd(deps, true, false), markCmd(deps, false, false), markCmd(deps, true, true), markCmd(deps, false, true))
	return g
}

func markCmd(deps Deps, read, thread bool) *cobra.Command {
	use, path := "mark", wire.PathReadMark
	if !read {
		use, path = "unmark", wire.PathReadUnmark
	}
	args, where := " <conversation>", "conversation"
	if thread {
		use += "-thread"
		args, where = " <conversation> <thread_ts>", "thread thread_ts of conversation"
	}
	short, long := "Mark a "+map[bool]string{false: "conversation", true: "thread"}[thread]+" read", `Mark the `+where+` read through --ts (default: the newest message
of it in the local archive).`
	tsUse := " [--ts <ts>]"
	if !read {
		short = "Mark a " + map[bool]string{false: "conversation", true: "thread"}[thread] + " unread from a message"
		long = `Make --ts and every later message of the ` + where + ` unread: the
marker moves to just before --ts, as Slack's "mark unread" does.`
		tsUse = " --ts <ts>"
	}
	cmd := &cobra.Command{
		Use:   use + args + tsUse,
		Short: short,
		Long: long + `
Reply: attempt_id, conversation (id), thread_ts (threads only), last_read
(everything at or before it is read).` + command.WritesHelp + writesHelp,
		Args: cobra.ExactArgs(map[bool]int{false: 1, true: 2}[thread]),
	}
	attempt := command.WriteFlags(cmd)
	var ts string
	cmd.Flags().StringVar(&ts, "ts", "", "message ts the change starts from")
	command.Finite(cmd, "read_marked", func(cmd *cobra.Command, args []string) (any, error) {
		req := wire.ReadMarkRequest{Conversation: args[0]}
		var err error
		if thread {
			if req.ThreadTS, err = normTS(cmd, "thread_ts", args[1]); err != nil {
				return nil, err
			}
		}
		switch {
		case ts != "":
			if req.TS, err = normTS(cmd, "--ts", ts); err != nil {
				return nil, err
			}
		case !read:
			return nil, command.UsageError(cmd, "--ts is required: the first message that becomes unread")
		}
		req.AttemptID = command.AttemptOr(attempt)
		return command.Write[wire.ReadMarked](cmd, deps.Daemon, path, req.AttemptID, req)
	})
	return cmd
}
