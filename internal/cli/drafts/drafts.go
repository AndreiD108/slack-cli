// Package drafts builds local draft reads and version-bound draft writes.
package drafts

import (
	"net/url"

	"github.com/spf13/cobra"

	"github.com/AndreiD108/slack-cli/internal/cli/command"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

// Deps are lazy command dependencies.
type Deps struct{ Daemon command.Daemon }

const fields = `
Draft fields: id feeds drafts get/edit/delete/send/schedule; version feeds
--version on edit/delete/send/schedule. state is ordinary or scheduled; scheduled_at is the native
publication time. conversation feeds conversations get; thread_ts feeds
threads replies with that conversation. attached means the draft occupies
its destination's composer. members identifies an unopened DM destination.
text is a plain rendering; blocks retains native rich_text formatting.
files contains id, name, title, mimetype, size. attachments retains native
metadata. Drafts are not messages and do not appear in message search.

Drafts refresh from Slack about every 30 seconds while connected. In freshness,
current means a recent complete refresh; hydrating means the first refresh is
in progress; stale means the last refresh was incomplete, late or failed, or
Slack is disconnected. listed_at is when the last full refresh started.
A local write does not make the whole list current.
`

const writeHelp = `
Ordinary draft create/edit/delete need no consent and never publish a message
or share a file. Editing or deleting a scheduled draft requires the existing
--consent-code. A scheduled edit preserves its time; delete cancels it.
If Slack sent it first, cancellation fails rather than claiming success.

--attempt-id replays the recorded result without another write or upload;
omit it only for a new write. Failures name details.attempt_id and
attempt_state. For uncertain or unknown, inspect attempts get <attempt_id>
and Slack before any new attempt. Use attempts get to check uploaded file IDs
after a failure.
Removing a draft or attachment reference never deletes the Slack file.
local_pending means Slack confirmed the write but the local archive update
is still pending; replay the same attempt to retry that local update.
`

// NewGroup builds the drafts group without opening files or contacting a daemon.
func NewGroup(d Deps) *cobra.Command {
	g := command.Group("drafts", "Read and manage unpublished Slack drafts", "Draft reads use the local archive. Ordinary draft changes need no consent; publication does.")
	g.AddCommand(list(d), get(d), create(d), edit(d), remove(d), send(d), schedule(d))
	return g
}

func list(d Deps) *cobra.Command {
	var q wire.DraftsQuery
	cmd := &cobra.Command{
		Use: "list", Short: "List ordinary and scheduled drafts from the archive", Args: cobra.NoArgs,
		Long: "List active drafts for the selected login. items contains drafts; next_cursor continues the page." + fields + command.ReadsHelp,
	}
	command.ListFlags(cmd, &q.Limit, &q.Cursor, 100)
	command.Finite(cmd, "drafts", func(cmd *cobra.Command, _ []string) (any, error) {
		return command.Fetch[wire.DraftList](cmd, d.Daemon, wire.PathDraftsList, q.Values())
	})
	return cmd
}

func get(d Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use: "get <id>", Short: "Read one draft from the archive", Args: cobra.ExactArgs(1),
		Long: "Read draft by its id from drafts list. The draft field holds its current local record." + fields + command.ReadsHelp,
	}
	command.Finite(cmd, "draft", func(cmd *cobra.Command, args []string) (any, error) {
		return command.Fetch[wire.DraftReply](cmd, d.Daemon, wire.PathDraftGet, url.Values{"id": {args[0]}})
	})
	return cmd
}

func create(d Deps) *cobra.Command {
	var req wire.DraftCreateRequest
	var input contentFlags
	cmd := &cobra.Command{
		Use: "create <conversation>", Short: "Create an ordinary draft in an empty composer", Args: cobra.ExactArgs(1),
		Long: "Create a draft in a conversation (id, name, #name, or @member). An occupied composer fails as conflict. --thread-ts selects a reply destination; --broadcast also shows that reply in the channel when it is later sent. Returns attempt_id and draft." + fields + writeHelp,
	}
	attempt := command.AttemptFlag(cmd)
	input.register(cmd)
	cmd.Flags().StringVar(&req.ThreadTS, "thread-ts", "", "parent message ts for a thread-reply draft")
	cmd.Flags().BoolVar(&req.Broadcast, "broadcast", false, "broadcast a thread reply when later sent; needs --thread-ts")
	command.Finite(cmd, "draft_written", func(cmd *cobra.Command, args []string) (any, error) {
		var err error
		req.DraftContent, err = input.read(cmd)
		if err != nil {
			return nil, err
		}
		if req.Text == nil && len(req.Blocks) == 0 && len(req.Files) == 0 {
			return nil, command.UsageError(cmd, "pass --text, --blocks, or --file")
		}
		if req.Broadcast && req.ThreadTS == "" {
			return nil, command.UsageError(cmd, "--broadcast needs --thread-ts")
		}
		req.Conversation, req.AttemptID = args[0], command.AttemptOr(attempt)
		return command.WriteWithin[wire.DraftWritten](cmd, d.Daemon, wire.PathDraftCreate, req.AttemptID, req, command.WriteTimeout+wire.UploadAllowance(input.bytes))
	})
	return cmd
}

func edit(d Deps) *cobra.Command {
	var req wire.DraftEditRequest
	var input contentFlags
	cmd := &cobra.Command{
		Use: "edit <id>", Short: "Edit a draft; scheduled content requires consent", Args: cobra.ExactArgs(1),
		Long: "Edit with --version from drafts get. A newer human revision fails as conflict. --text or --blocks replaces all content; omitted content, destination, native metadata, and existing files stay unchanged. --file adds private uploads; --remove-file drops a reference. Returns attempt_id and draft." + fields + writeHelp,
	}
	attempt := command.AttemptFlag(cmd)
	input.register(cmd)
	cmd.Flags().StringVar(&req.Version, "version", "", "exact version from drafts get (required)")
	cmd.Flags().StringArrayVar(&req.RemoveFiles, "remove-file", nil, "existing file id to detach; repeatable; does not delete the file")
	command.RequireConsent(cmd)
	command.Finite(cmd, "draft_written", func(cmd *cobra.Command, args []string) (any, error) {
		if err := versionFlag(cmd, req.Version); err != nil {
			return nil, err
		}
		var err error
		req.DraftContent, err = input.read(cmd)
		if err != nil {
			return nil, err
		}
		if req.Text == nil && len(req.Blocks) == 0 && len(req.Files) == 0 && len(req.RemoveFiles) == 0 {
			return nil, command.UsageError(cmd, "pass --text, --blocks, --file, or --remove-file")
		}
		req.ID, req.AttemptID = args[0], command.AttemptOr(attempt)
		path := wire.PathDraftEdit
		if cmd.Flags().Changed(command.ConsentFlag) {
			path = wire.PathDraftEditConsented
		}
		return command.WriteWithin[wire.DraftWritten](cmd, d.Daemon, path, req.AttemptID, req, command.WriteTimeout+wire.UploadAllowance(input.bytes))
	})
	return cmd
}

func remove(d Deps) *cobra.Command {
	var req wire.DraftTarget
	cmd := &cobra.Command{
		Use: "delete <id>", Short: "Delete a draft; canceling a schedule requires consent", Args: cobra.ExactArgs(1),
		Long: "Delete with --version from drafts get. A newer revision fails as conflict. Returns attempt_id, id, and the terminal version. Referenced files remain in Slack." + writeHelp,
	}
	attempt := command.AttemptFlag(cmd)
	cmd.Flags().StringVar(&req.Version, "version", "", "exact version from drafts get (required)")
	command.RequireConsent(cmd)
	command.Finite(cmd, "draft_deleted", func(cmd *cobra.Command, args []string) (any, error) {
		if err := versionFlag(cmd, req.Version); err != nil {
			return nil, err
		}
		req.ID, req.AttemptID = args[0], command.AttemptOr(attempt)
		path := wire.PathDraftDelete
		if cmd.Flags().Changed(command.ConsentFlag) {
			path = wire.PathDraftDeleteConsented
		}
		return command.Write[wire.DraftDeleted](cmd, d.Daemon, path, req.AttemptID, req)
	})
	return cmd
}
