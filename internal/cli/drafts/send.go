package drafts

import (
	"github.com/AndreiD108/slack-cli/internal/cli/command"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/spf13/cobra"
)

func send(d Deps) *cobra.Command {
	var req wire.DraftTarget
	cmd := &cobra.Command{Use: "send <id>", Short: "Publish an ordinary or scheduled draft now with consent", Args: cobra.ExactArgs(1), Long: `Send the revision inspected with drafts get, including its native formatting,
files, destination, and thread/broadcast context. Slack consumes the draft;
sending a scheduled draft now prevents its later scheduled publication.
The final pre-send read checks --version. Edits after authorization are the
human's responsibility; publication has no atomic version check.

Returns attempt_id, id, state sent, conversation, and ts. conversation and ts
feed messages get. cleanup_pending means the message was confirmed but native
draft consumption was not verified. Inspect the draft in Slack; do not send
again or delete a changed draft. Replaying this attempt never publishes again.
` + writeHelp}
	attempt := command.AttemptFlag(cmd)
	command.RequireConsent(cmd)
	cmd.Flags().StringVar(&req.Version, "version", "", "exact version from drafts get (required)")
	command.Finite(cmd, "draft_sent", func(cmd *cobra.Command, args []string) (any, error) {
		if err := versionFlag(cmd, req.Version); err != nil {
			return nil, err
		}
		req.ID, req.AttemptID = args[0], command.AttemptOr(attempt)
		return command.Write[wire.DraftSent](cmd, d.Daemon, wire.PathDraftSend, req.AttemptID, req)
	})
	return cmd
}
