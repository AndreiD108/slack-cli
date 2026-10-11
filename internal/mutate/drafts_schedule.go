package mutate

import (
	"context"
	"time"

	"github.com/AndreiD108/slack-cli/internal/apply"
	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
)

// ScheduleDraft schedules or reschedules the inspected native revision on Slack.
func (m *Mutator) ScheduleDraft(ctx context.Context, l Login, req wire.DraftScheduleRequest) (any, error) {
	if err := checkDraftTarget(req.ID, req.Version); err != nil {
		return nil, err
	}
	var want slackapi.Draft
	var accepted slackapi.DraftReply
	return m.run(ctx, l, req.AttemptID, operation{
		name: wire.OpDraftSchedule, target: req, verify: draftVerify(req.AttemptID),
		send: func(ctx context.Context) (any, error) {
			before, err := activeDraft(ctx, l, req.ID, req.Version, true)
			if err != nil {
				return nil, err
			}
			if err := checkDraftSchedule(req.At, time.Now()); err != nil {
				return nil, err
			}
			if err := m.pinDraft(ctx, req.AttemptID, before.Draft); err != nil {
				return nil, err
			}
			want = before.Draft
			want.Scheduled, want.FromComposer = req.At, true
			accepted, err = l.Slack.UpdateDraft(ctx, want, req.Version)
			return okSummary(map[string]any{"draft_id": req.ID, "scheduled_at": req.At, "state": "scheduled"}), err
		},
		check: func(ctx context.Context) (any, []apply.Event, error) {
			return m.checkDraftWrite(ctx, l, req.AttemptID, want, accepted, req.Version, false)
		},
	})
}

func checkDraftSchedule(at int64, now time.Time) error {
	if at < now.Unix()+60 || at > now.Unix()+120*24*60*60 {
		return failure.New(failure.Usage, "schedule time is outside Slack's scheduling window", "pass --at at least two minutes ahead to allow transit time, and no more than 120 days ahead")
	}
	return nil
}
