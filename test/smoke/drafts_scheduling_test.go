//go:build smoke

package smoke

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
	"github.com/AndreiD108/slack-cli/test/smoke/harness"
)

func testDraftScheduling(t *testing.T) {
	l := harness.NewLane(t)
	ch := publicationFixture(t, l, "schedule")
	parent := l.Mutate("messages", "send", ch, "--text", "Synthetic scheduled parent")["ts"].(string)
	made := publicationDraft(t, l, ch, parent, "*Synthetic scheduled* <https://example.test/schedule|link>")
	at := time.Now().Add(4 * time.Minute).Truncate(time.Second)
	schedule := []string{"drafts", "schedule", made.Draft.ID, "--version", made.Draft.Version, "--at", at.Format(time.RFC3339), "--attempt-id", l.RunID.Name("schedule")}
	assert.Equal(t, 4, l.Run(schedule...).Exit)
	accepted := draftMutation[wire.DraftWritten](t, l, schedule...)
	assert.Equal(t, "scheduled", accepted.Draft.State)
	assert.Equal(t, 4, l.Run("drafts", "edit", made.Draft.ID, "--version", accepted.Draft.Version, "--text", "unauthorized").Exit)
	edited := draftMutation[wire.DraftWritten](t, l, "drafts", "edit", made.Draft.ID, "--version", accepted.Draft.Version, "--text", "*Synthetic edited* <https://example.test/schedule|link>")
	assert.Equal(t, accepted.Draft.ScheduledAt, edited.Draft.ScheduledAt)
	at = time.Now().Add(2 * time.Minute).Truncate(time.Second)
	rescheduled := draftMutation[wire.DraftWritten](t, l, "drafts", "schedule", made.Draft.ID, "--version", edited.Draft.Version, "--at", at.Format(time.RFC3339))
	assert.Equal(t, at.UTC().Format(time.RFC3339), rescheduled.Draft.ScheduledAt)
	require.NoError(t, l.StopDaemon())
	running := false
	t.Cleanup(func() {
		if !running {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			assert.NoError(t, l.StartDaemon(ctx))
		}
	})
	waitDraftInstant(t, at.Add(15*time.Second))
	// Read directly before restart: the daemon cannot have delivered this message.
	raw, err := l.DirectSlackRead(t.Context(), "conversations.replies", map[string]string{"channel": ch, "ts": parent, "limit": "100"})
	require.NoError(t, err)
	var history struct {
		Messages []slackapi.Message `json:"messages"`
	}
	require.NoError(t, json.Unmarshal(raw, &history))
	require.Len(t, history.Messages, 2)
	checkDraftPublication(t, history.Messages[1], rescheduled.Draft)
	require.NoError(t, l.StartDaemon(t.Context()))
	running = true
	replay := draftMutation[wire.DraftWritten](t, l, schedule...)
	assert.Equal(t, accepted, replay, "schedule replay reports acceptance, not later delivery")

	cancel := publicationDraft(t, l, ch, "", "Synthetic canceled schedule")
	cancelAt := time.Now().Add(2 * time.Minute).Truncate(time.Second)
	cancel = draftMutation[wire.DraftWritten](t, l, "drafts", "schedule", cancel.Draft.ID, "--version", cancel.Draft.Version, "--at", cancelAt.Format(time.RFC3339))
	assert.Equal(t, 4, l.Run("drafts", "delete", cancel.Draft.ID, "--version", cancel.Draft.Version).Exit)
	draftMutation[wire.DraftDeleted](t, l, "drafts", "delete", cancel.Draft.ID, "--version", cancel.Draft.Version)

	near := publicationDraft(t, l, ch, "", "Synthetic near-send cancellation")
	nearAt := time.Now().Add(2 * time.Minute).Truncate(time.Second)
	near = draftMutation[wire.DraftWritten](t, l, "drafts", "schedule", near.Draft.ID, "--version", near.Draft.Version, "--at", nearAt.Format(time.RFC3339))
	waitDraftInstant(t, nearAt.Add(-time.Second))
	result, err := l.ExecMutation(t.Context(), "drafts", "delete", near.Draft.ID, "--version", near.Draft.Version)
	if result.Exit == 0 {
		require.NoError(t, err)
	} else {
		require.Contains(t, []int{5, 6, 7}, result.Exit, l.Redact(string(result.Stderr)))
	}
	waitDraftInstant(t, nearAt.Add(15*time.Second))
	raw, err = l.SlackCall(t.Context(), "drafts.info", map[string]string{"draft_id": near.Draft.ID})
	require.NoError(t, err)
	var terminal slackapi.DraftReply
	require.NoError(t, json.Unmarshal(raw, &terminal))
	if result.Exit == 0 {
		assert.True(t, terminal.Draft.Deleted)
		assert.False(t, terminal.Draft.Sent)
	} else {
		assert.Contains(t, []int{5, 6, 7}, result.Exit, l.Redact(string(result.Stderr)))
		assert.True(t, terminal.Draft.Sent, "a failed near-send cancel must report the observed publication race")
	}
	for _, m := range publicationHistory(t, l, ch, "") {
		assert.NotContains(t, m.Text, "Synthetic canceled schedule")
		if result.Exit == 0 {
			assert.NotContains(t, m.Text, "Synthetic near-send cancellation")
		}
	}
}
