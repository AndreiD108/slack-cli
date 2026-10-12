package sync

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/coverage"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

func fullAt(r *rates, now time.Time, done, remaining int) wire.SyncProgress {
	l := wire.SyncLogin{State: wire.SyncSyncing, Tiers: wire.SyncTiers{Segments: []wire.SyncSegment{
		{UntilDays: 60, SyncProgress: wire.SyncProgress{Done: done, Remaining: remaining}},
	}}}
	r.fill(now, &l)
	return lastSegment(l.Tiers)
}

func TestRatesETAFromTheFirstPendingObservation(t *testing.T) {
	var r rates
	t0 := time.Unix(1_800_000_000, 0)

	assert.Zero(t, fullAt(&r, t0, 100, 120).ETASeconds, "the first observation anchors")
	assert.Zero(t, fullAt(&r, t0.Add(10*time.Minute), 100, 120).ETASeconds, "no ETA while done has not moved")

	p := fullAt(&r, t0.Add(30*time.Minute), 130, 90)
	assert.InDelta(t, 60.0, p.RatePerHour, 0.001, "30 done in half an hour")
	assert.Equal(t, int64(90*60), p.ETASeconds, "90 left at 60 an hour")

	p = fullAt(&r, t0.Add(60*time.Minute), 160, 60)
	assert.Equal(t, int64(3600), p.ETASeconds, "cumulative since the anchor")
}

func TestRatesAnchorResetsWhenATierReopens(t *testing.T) {
	var r rates
	t0 := time.Unix(1_800_000_000, 0)
	fullAt(&r, t0, 0, 10)
	require.NotZero(t, fullAt(&r, t0.Add(time.Hour), 10, 1).ETASeconds)
	assert.Zero(t, fullAt(&r, t0.Add(2*time.Hour), 11, 0).ETASeconds, "a done tier has no ETA")

	assert.Zero(t, fullAt(&r, t0.Add(3*time.Hour), 11, 5).ETASeconds, "a reopened tier anchors again")
	p := fullAt(&r, t0.Add(3*time.Hour+30*time.Minute), 12, 4)
	assert.InDelta(t, 2.0, p.RatePerHour, 0.001, "the rate counts from the new anchor only")
	assert.Equal(t, int64(2*3600), p.ETASeconds)
}

func TestRatesDoneGoingBackAnchorsAgain(t *testing.T) {
	var r rates
	t0 := time.Unix(1_800_000_000, 0)
	fullAt(&r, t0, 50, 10)
	assert.Zero(t, fullAt(&r, t0.Add(time.Hour), 40, 20).ETASeconds)
	assert.Equal(t, int64(3600), fullAt(&r, t0.Add(2*time.Hour), 60, 20).ETASeconds)
}

func TestRatesRaisedFloorAnchorsTheFullTierAgain(t *testing.T) {
	var r rates
	t0 := time.Unix(1_800_000_000, 0)
	const floor, raised = "1700000000.000000", "1690000000.000000"
	rows := make([]coverage.Listed, 4)
	for i := range rows {
		rows[i] = coverage.Listed{Row: coverage.Row{State: coverage.Stale}, Kind: "channel", Joined: true}
	}
	capAt := func(i int, oldest string) {
		rows[i].HistoryExhausted, rows[i].HistoryCapped, rows[i].OldestTS = true, true, oldest
	}
	observe := func(now time.Time, floor string) wire.SyncProgress {
		l := wire.SyncLogin{State: wire.SyncSyncing}
		l.Tiers, _ = tiers(rows, floorAt(floor), now)
		r.fill(now, &l)
		return lastSegment(l.Tiers)
	}
	capAt(0, floor)
	observe(t0, floor)
	capAt(1, floor)
	require.Equal(t, int64(2*3600), observe(t0.Add(time.Hour), floor).ETASeconds, "1 an hour, 2 left")

	p := observe(t0.Add(2*time.Hour), raised)
	assert.Equal(t, wire.SyncProgress{Remaining: 4}, p, "both capped rows pending again; no ETA from the old anchor")
	capAt(0, raised)
	assert.Equal(t, int64(3*1800), observe(t0.Add(2*time.Hour+30*time.Minute), raised).ETASeconds,
		"rated from the raise: 1 in 30 minutes, 3 left")
}

func TestRatesRepairAnchorDropsWithTheTier(t *testing.T) {
	var r rates
	t0 := time.Unix(1_800_000_000, 0)
	repairAt := func(now time.Time, p *wire.SyncProgress) *wire.SyncProgress {
		l := wire.SyncLogin{State: wire.SyncSyncing, Tiers: wire.SyncTiers{Repair: p}}
		r.fill(now, &l)
		return l.Tiers.Repair
	}
	repairAt(t0, &wire.SyncProgress{Done: 0, Remaining: 10})
	repairAt(t0.Add(time.Minute), nil)
	assert.Zero(t, repairAt(t0.Add(2*time.Minute), &wire.SyncProgress{Done: 5, Remaining: 5}).ETASeconds,
		"a repair owed again anchors again")
}

func TestRatesMessagesPerMinute(t *testing.T) {
	var r rates
	t0 := time.Unix(1_800_000_000, 0)
	r.wrote(t0, 200)
	r.wrote(t0.Add(500*time.Millisecond), 50)
	r.wrote(t0.Add(30*time.Second), 100)
	r.wrote(t0.Add(40*time.Second), 0)
	assert.Equal(t, int64(350), r.perMinute(t0.Add(59*time.Second)))
	assert.Equal(t, int64(100), r.perMinute(t0.Add(60*time.Second)), "the first second left the window")
	assert.Zero(t, r.perMinute(t0.Add(90*time.Second)))

	r.wrote(t0.Add(120*time.Second), 7) // reuses the bucket of t0
	assert.Equal(t, int64(7), r.perMinute(t0.Add(120*time.Second)), "a reused bucket starts over")
}

func TestRatesMessageRateOnlyWhileSyncing(t *testing.T) {
	var r rates
	now := time.Unix(1_800_000_000, 0)
	r.wrote(now, 30)
	l := wire.SyncLogin{State: wire.SyncSyncing}
	r.fill(now, &l)
	require.NotNil(t, l.MessagesPerMinute)
	assert.Equal(t, int64(30), *l.MessagesPerMinute)

	idle := wire.SyncLogin{State: wire.SyncIdle}
	r.fill(now, &idle)
	assert.Nil(t, idle.MessagesPerMinute)

	var fresh rates
	quiet := wire.SyncLogin{State: wire.SyncSyncing}
	fresh.fill(now, &quiet)
	require.NotNil(t, quiet.MessagesPerMinute, "zero is reported while syncing")
	assert.Zero(t, *quiet.MessagesPerMinute)
}

func TestRatesPlannerResetsFinishedTiers(t *testing.T) {
	var r rates
	t0 := time.Unix(1_800_000_000, 0)
	l := wire.SyncLogin{State: wire.SyncSyncing, Tiers: wire.SyncTiers{
		Segments: []wire.SyncSegment{
			{UntilDays: 7, SyncProgress: wire.SyncProgress{Done: 10, Remaining: 5}},
			{UntilDays: 60, SyncProgress: wire.SyncProgress{Done: 3, Remaining: 12}},
		},
		Repair:   &wire.SyncProgress{Done: 1, Remaining: 20},
		Unjoined: wire.SyncUnjoined{History: wire.SyncProgress{Done: 2, Remaining: 9}},
	}}
	r.fill(t0, &l)
	require.Len(t, r.anchors, 4)

	// Segment work preempts unjoined: no unjoined unit runs, but its history
	// remains, so its anchor and cumulative rate stay.
	r.planned(l.Tiers, true)
	assert.Len(t, r.anchors, 4, "a tier with work remaining keeps its anchor")

	// The last segment finishes and reopens with no status read in between.
	done := l.Tiers
	done.Segments = []wire.SyncSegment{l.Tiers.Segments[0], {UntilDays: 60, SyncProgress: wire.SyncProgress{Done: 15}}}
	r.planned(done, true)
	assert.NotContains(t, r.anchors, "segment/60")
	assert.Contains(t, r.anchors, "segment/7")
	l.Tiers.Segments[1].SyncProgress = wire.SyncProgress{Done: 15, Remaining: 1}
	l.Tiers.Unjoined.History = wire.SyncProgress{Done: 4, Remaining: 7}
	r.fill(t0.Add(48*time.Hour), &l)
	assert.Zero(t, l.Tiers.Segments[1].ETASeconds, "the reopened tier anchors again")
	assert.Equal(t, int64(7*24*3600), l.Tiers.Unjoined.History.ETASeconds, "unjoined rates since its first anchor: 2 in 48h")
	l.Tiers.Segments[1].SyncProgress = wire.SyncProgress{Done: 16, Remaining: 1}
	r.fill(t0.Add(49*time.Hour), &l)
	assert.Equal(t, int64(3600), l.Tiers.Segments[1].ETASeconds, "rated from the new anchor, not the first cycle")

	r.planned(l.Tiers, false)
	assert.NotContains(t, r.anchors, "repair", "a repair no longer owed drops its anchor")

	r.planned(wire.SyncTiers{Segments: []wire.SyncSegment{{UntilDays: 120, SyncProgress: wire.SyncProgress{Remaining: 3}}}}, true)
	assert.NotContains(t, r.anchors, "segment/7", "a segment the floor no longer has drops its anchor")
}
