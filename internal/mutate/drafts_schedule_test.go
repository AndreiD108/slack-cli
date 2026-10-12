package mutate

import (
	"encoding/json"
	"math"
	"testing"
	"time"

	"github.com/AndreiD108/slack-cli/internal/store/attempts"
	"github.com/AndreiD108/slack-cli/internal/store/userstate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/fakeslack"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
)

func TestDraftScheduleAcceptanceRescheduleAndReplay(t *testing.T) {
	f := newFixture(t)
	d := f.humanDraft("C1")
	at := time.Now().Add(time.Hour).Unix()
	req := wire.DraftScheduleRequest{DraftTarget: wire.DraftTarget{AttemptID: "schedule-first", ID: d.ID, Version: d.Version}, At: at}
	made := decode[wire.DraftWritten](t)(f.m.ScheduleDraft(t.Context(), f.login, req))
	assert.Equal(t, "scheduled", made.Draft.State)
	assert.Equal(t, time.Unix(at, 0).UTC().Format(time.RFC3339), made.Draft.ScheduledAt)
	assert.False(t, made.Draft.Attached)
	assert.JSONEq(t, string(d.Blocks), string(made.Draft.Blocks))
	assert.Empty(t, f.srv.RequestsFor("chat.postMessage"))
	assert.Empty(t, f.eventKinds())
	a := f.attempt(req.AttemptID)
	assert.Equal(t, attempts.AttemptConfirmed, a.State)
	var snapshot slackapi.Draft
	require.NoError(t, json.Unmarshal(a.Snapshot, &snapshot))
	assert.Equal(t, d.Version, snapshot.Version)
	assert.JSONEq(t, string(d.Blocks), string(snapshot.Blocks))
	assert.JSONEq(t, string(d.Destinations), string(snapshot.Destinations))
	assert.Equal(t, d.FileIDs, snapshot.FileIDs)
	assert.Zero(t, snapshot.Scheduled)

	reschedule := wire.DraftScheduleRequest{DraftTarget: wire.DraftTarget{AttemptID: "schedule-next", ID: d.ID, Version: made.Draft.Version}, At: at + 3600}
	changed := decode[wire.DraftWritten](t)(f.m.ScheduleDraft(t.Context(), f.login, reschedule))
	assert.Equal(t, time.Unix(at+3600, 0).UTC().Format(time.RFC3339), changed.Draft.ScheduledAt)
	assert.JSONEq(t, string(made.Draft.Blocks), string(changed.Draft.Blocks))

	d.Sent, d.Version = true, ""
	f.ws.PutDraft(d)
	again := decode[wire.DraftWritten](t)(f.m.ScheduleDraft(t.Context(), f.login, req))
	assert.Equal(t, made, again, "acceptance remains distinct from later delivery")
	assert.Len(t, f.srv.RequestsFor("drafts.update"), 2)
	req.At++
	_, err := f.m.ScheduleDraft(t.Context(), f.login, req)
	assert.Equal(t, failure.Usage, failed(t, err).Class)
	assert.Len(t, f.srv.RequestsFor("drafts.update"), 2)
}

func TestDraftScheduleAcceptedBeforeDeliveryReadBack(t *testing.T) {
	f := newFixture(t)
	d := f.humanDraft("C1")
	version := d.Version
	at := time.Now().Add(time.Hour).Unix()
	f.srv.Inject("drafts.info", fakeslack.Before(func() {}), fakeslack.Before(func() {
		d.Scheduled, d.FromComposer, d.Sent, d.Version = 0, false, true, ""
		d.Blocks = json.RawMessage(`[]`)
		d = f.ws.PutDraft(d)
	}))
	got := decode[wire.DraftWritten](t)(f.m.ScheduleDraft(t.Context(), f.login, wire.DraftScheduleRequest{DraftTarget: wire.DraftTarget{AttemptID: "accepted-then-sent", ID: d.ID, Version: version}, At: at}))
	assert.Equal(t, "scheduled", got.Draft.State)
	assert.Equal(t, attempts.AttemptConfirmed, f.attempt("accepted-then-sent").State)
	row, err := userstate.GetDraft(f.st, t.Context(), team, self, d.ID)
	require.NoError(t, err)
	assert.True(t, row.Sent)
}

func TestDraftScheduleRejectsConcurrentHumanEdit(t *testing.T) {
	f := newFixture(t)
	d := f.humanDraft("C1")
	version := d.Version
	f.srv.Inject("drafts.update", fakeslack.Before(func() {
		d.Version = ""
		d = f.ws.PutDraft(d)
	}))
	_, err := f.m.ScheduleDraft(t.Context(), f.login, wire.DraftScheduleRequest{DraftTarget: wire.DraftTarget{AttemptID: "schedule-race", ID: d.ID, Version: version}, At: time.Now().Add(time.Hour).Unix()})
	assert.Equal(t, failure.Conflict, failed(t, err).Class)
	got, err := f.login.Slack.DraftInfo(t.Context(), d.ID)
	require.NoError(t, err)
	assert.Zero(t, got.Draft.Scheduled)
	assert.Equal(t, d.Version, got.Draft.Version)
}

func TestScheduledCancelCannotClaimAlreadySentDraft(t *testing.T) {
	f := newFixture(t)
	d := f.humanDraft("C1")
	d.Scheduled, d.FromComposer, d.Version = time.Now().Add(time.Minute).Unix(), true, ""
	d = f.ws.PutDraft(d)
	expected := d.Version
	f.srv.Inject("drafts.delete", fakeslack.Before(func() {
		d.Sent, d.Version = true, ""
		d = f.ws.PutDraft(d)
	}))
	_, err := f.m.DeleteDraftConsented(t.Context(), f.login, wire.DraftTarget{AttemptID: "cancel-too-late", ID: d.ID, Version: expected})
	assert.Equal(t, failure.NotFound, failed(t, err).Class)
	got, err := f.login.Slack.DraftInfo(t.Context(), d.ID)
	require.NoError(t, err)
	assert.True(t, got.Draft.Sent)
	assert.False(t, got.Draft.Deleted)
}

func TestUncertainScheduleDoesNotRepeat(t *testing.T) {
	f := newFixture(t)
	d := f.humanDraft("C1")
	f.srv.Inject("drafts.update", fakeslack.Reset())
	req := wire.DraftScheduleRequest{DraftTarget: wire.DraftTarget{AttemptID: "schedule-uncertain", ID: d.ID, Version: d.Version}, At: time.Now().Add(time.Hour).Unix()}
	_, err := f.m.ScheduleDraft(t.Context(), f.login, req)
	assert.Equal(t, "uncertain", failed(t, err).Details[wire.DetailAttemptState])
	assert.NotEmpty(t, f.attempt(req.AttemptID).Snapshot)
	before := len(f.srv.Requests())
	_, err = f.m.ScheduleDraft(t.Context(), f.login, req)
	assert.Equal(t, "uncertain", failed(t, err).Details[wire.DetailAttemptState])
	assert.Len(t, f.srv.Requests(), before)
}

func TestDraftScheduleBounds(t *testing.T) {
	now := time.Unix(1800000000, 0)
	for _, at := range []int64{math.MinInt64, now.Unix() - 1, now.Unix() + 59, now.Unix() + 120*24*3600 + 1, math.MaxInt64} {
		require.Error(t, checkDraftSchedule(at, now))
	}
	for _, at := range []int64{now.Unix() + 60, now.Unix() + 120, now.Unix() + 120*24*3600} {
		require.NoError(t, checkDraftSchedule(at, now))
	}
}
