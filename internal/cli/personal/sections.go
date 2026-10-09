package personal

import (
	"github.com/spf13/cobra"

	"github.com/AndreiD108/slack-cli/internal/cli/command"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

const sectionWriteReply = `
Reply: attempt_id, section (as Slack holds it after the write).
Section fields: ` + sectionFields + `.`

func sectionsGroup(deps Deps) *cobra.Command {
	g := command.Group("sections", "List and change the login's sidebar sections",
		`The login's sidebar: Slack's built-in sections and the login's own (type
standard), in sidebar order, each with its conversations. Commands take
section ids from `+"`sections list`"+`; names are not unique and never select one.`)
	g.AddCommand(sectionsListCmd(deps), sectionCreateCmd(deps), sectionRenameCmd(deps), sectionDeleteCmd(deps),
		sectionMoveCmd(deps), sectionChannelsCmd(deps, true), sectionChannelsCmd(deps, false))
	return g
}

func sectionsListCmd(deps Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List sidebar sections in order",
		Long: `List the sidebar sections in sidebar order with their conversations.
Reply: items, freshness of the sections resource.
Section fields: ` + sectionFields + `.` + command.ReadsHelp,
		Args: cobra.NoArgs,
	}
	command.Finite(cmd, "sections", func(cmd *cobra.Command, _ []string) (any, error) {
		return command.Fetch[wire.SectionList](cmd, deps.Daemon, wire.PathSections, nil)
	})
	return cmd
}

func sectionCreateCmd(deps Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "create <name> [--emoji <name>]",
		Short: "Create a section, placed last",
		Long:  `Create a section of the login's own; Slack places it last.` + sectionWriteReply + command.WritesHelp + writesHelp,
		Args:  cobra.ExactArgs(1),
	}
	attempt := command.WriteFlags(cmd)
	var emoji string
	cmd.Flags().StringVar(&emoji, "emoji", "", "emoji name without colons")
	command.Finite(cmd, "section", func(cmd *cobra.Command, args []string) (any, error) {
		id := command.AttemptOr(attempt)
		return command.Write[wire.SectionWritten](cmd, deps.Daemon, wire.PathSectionCreate, id,
			wire.SectionCreateRequest{AttemptID: id, Name: args[0], Emoji: emoji})
	})
	return cmd
}

func sectionRenameCmd(deps Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "rename <id> <name>",
		Short: "Rename a section",
		Long: `Rename one of the login's own sections; its emoji and place stay.` +
			sectionWriteReply + command.WritesHelp + writesHelp,
		Args: cobra.ExactArgs(2),
	}
	attempt := command.WriteFlags(cmd)
	command.Finite(cmd, "section", func(cmd *cobra.Command, args []string) (any, error) {
		id := command.AttemptOr(attempt)
		return command.Write[wire.SectionWritten](cmd, deps.Daemon, wire.PathSectionRename, id,
			wire.SectionRenameRequest{AttemptID: id, Section: args[0], Name: args[1]})
	})
	return cmd
}

func sectionDeleteCmd(deps Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "delete <id>",
		Short: "Delete a section",
		Long: `Delete one of the login's own sections; Slack moves its conversations back
to the built-in sections.
Reply: attempt_id, section (the deleted id).` + command.WritesHelp + writesHelp,
		Args: cobra.ExactArgs(1),
	}
	attempt := command.WriteFlags(cmd)
	command.Finite(cmd, "section_deleted", func(cmd *cobra.Command, args []string) (any, error) {
		id := command.AttemptOr(attempt)
		return command.Write[wire.SectionDeleted](cmd, deps.Daemon, wire.PathSectionDelete, id,
			wire.SectionTarget{AttemptID: id, Section: args[0]})
	})
	return cmd
}

func sectionMoveCmd(deps Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "move <id> --after <id>",
		Short: "Move a section right after another",
		Long: `Move one of the login's own sections to right after the --after section,
which may be a built-in one.` + sectionWriteReply + command.WritesHelp + writesHelp,
		Args: cobra.ExactArgs(1),
	}
	attempt := command.WriteFlags(cmd)
	var after string
	cmd.Flags().StringVar(&after, "after", "", "id of the section to follow (required)")
	command.Finite(cmd, "section", func(cmd *cobra.Command, args []string) (any, error) {
		if after == "" {
			return nil, command.UsageError(cmd, "--after is required")
		}
		id := command.AttemptOr(attempt)
		return command.Write[wire.SectionWritten](cmd, deps.Daemon, wire.PathSectionMove, id,
			wire.SectionMoveRequest{AttemptID: id, Section: args[0], After: after})
	})
	return cmd
}

func sectionChannelsCmd(deps Deps, insert bool) *cobra.Command {
	use, short, path := "add", "Move conversations into a section", wire.PathSectionAdd
	long := `Move each conversation into the section; Slack keeps a conversation in one
section, so it leaves any other.`
	if !insert {
		use, short, path = "remove", "Take conversations out of a section", wire.PathSectionRemove
		long = `Take each conversation out of the section; Slack shows it in its built-in
section again.`
	}
	cmd := &cobra.Command{
		Use:   use + " <id> <conversation>...",
		Short: short,
		Long:  long + sectionWriteReply + command.WritesHelp + writesHelp,
		Args:  cobra.MinimumNArgs(2),
	}
	attempt := command.WriteFlags(cmd)
	command.Finite(cmd, "section", func(cmd *cobra.Command, args []string) (any, error) {
		id := command.AttemptOr(attempt)
		return command.Write[wire.SectionWritten](cmd, deps.Daemon, path, id,
			wire.SectionChannelsRequest{AttemptID: id, Section: args[0], Conversations: args[1:]})
	})
	return cmd
}
