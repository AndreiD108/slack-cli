package drafts

import (
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/AndreiD108/slack-cli/internal/cli/command"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

func schedule(d Deps) *cobra.Command {
	var req wire.DraftScheduleRequest
	var at string
	cmd := &cobra.Command{Use: "schedule <id>", Short: "Schedule or reschedule a draft on Slack with consent", Args: cobra.ExactArgs(1), Long: `Schedule the revision inspected with drafts get. --at is an absolute RFC 3339
instant with Z or an explicit offset, for example 2027-01-15T09:30:00+02:00.
Dates, local times, relative durations, and fractional seconds are refused.
Choose at least two minutes ahead for transit time and at most 120 days ahead.
Slack performs delivery even while the daemon is stopped. Rescheduling keeps
content, destination, formatting, and attachments.

Returns attempt_id and draft with state scheduled, id, version, and scheduled_at.
This confirms scheduling acceptance, not eventual delivery. Read drafts list/get
with freshness to inspect later state. A vanished draft is not proof of delivery.
` + fields + writeHelp}
	attempt := command.AttemptFlag(cmd)
	command.RequireConsent(cmd)
	cmd.Flags().StringVar(&req.Version, "version", "", "exact version from drafts get (required)")
	cmd.Flags().StringVar(&at, "at", "", "absolute RFC 3339 instant with timezone and whole seconds (required)")
	command.Finite(cmd, "draft_scheduled", func(cmd *cobra.Command, args []string) (any, error) {
		if err := versionFlag(cmd, req.Version); err != nil {
			return nil, err
		}
		parsed, err := time.Parse(time.RFC3339, at)
		if err != nil || strings.Contains(at, ".") {
			return nil, command.UsageError(cmd, "pass --at as RFC 3339 with Z or an explicit offset, without fractional seconds")
		}
		req.ID, req.AttemptID, req.At = args[0], command.AttemptOr(attempt), parsed.Unix()
		return command.Write[wire.DraftWritten](cmd, d.Daemon, wire.PathDraftSchedule, req.AttemptID, req)
	})
	return cmd
}
