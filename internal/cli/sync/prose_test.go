package sync

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

func TestRenderProse(t *testing.T) {
	s := wire.SyncStatus{Logins: []wire.SyncLogin{
		{
			Login: "acme", Workspace: "acme.slack.com", TeamID: "T0123", State: wire.SyncSyncing, Phase: "repair",
			Tiers: wire.SyncTiers{
				Segments: []wire.SyncSegment{
					{UntilDays: 7, SyncProgress: wire.SyncProgress{Done: 64}},
					{UntilDays: 30, SyncProgress: wire.SyncProgress{Done: 50, Remaining: 14}},
					{UntilDays: 60, SyncProgress: wire.SyncProgress{Done: 40, Exhausted: 30, Capped: 10, Remaining: 24}},
				},
				Partial: map[string]int{"plan_limit": 3, "left_private": 1},
				Repair:  &wire.SyncProgress{Done: 6, Remaining: 58},
				Unjoined: wire.SyncUnjoined{
					History: wire.SyncProgress{Done: 40, Exhausted: 40, Remaining: 2}, NotMember: 5, RescanEvery: "24h",
					OldestRescanAt: "2026-10-09T01:00:00Z",
				},
			},
			Feed:           wire.SyncFeed{State: wire.FeedLive, Since: "2026-10-10T00:30:00Z", Current: 60, Reconciling: 4},
			Messages:       250000,
			OldestTS:       "1748736000.000100",
			HistoryDays:    60,
			HistoryFloorTS: "1754784000.000000",
			PaceIntervalMS: 1250,
			LastError: &wire.SyncLastError{
				Unit: "history/C0123", At: "2026-10-10T01:00:00Z", Message: "slackapi: conversations.history: slack error ratelimited",
			},
		},
		{
			Login: "old", Workspace: "old.slack.com", TeamID: "T0456", State: wire.SyncDisabled,
			NextStep: "run `slack-cli sync enable --login old` to start it",
			Tiers: wire.SyncTiers{
				Segments: []wire.SyncSegment{{UntilDays: 7, SyncProgress: wire.SyncProgress{Done: 2}}, {UntilDays: 60, SyncProgress: wire.SyncProgress{Done: 2}}},
				Unjoined: wire.SyncUnjoined{RescanEvery: "24h"},
			},
			Feed:     wire.SyncFeed{State: wire.FeedOff, Current: 2},
			Messages: 5, HistoryDays: 60,
		},
		{
			Login: "gone", Workspace: "gone.slack.com", TeamID: "T0789", State: wire.SyncBlocked,
			NextStep: "run `slack-cli auth login` again",
			Feed:     wire.SyncFeed{State: wire.FeedOff},
		},
	}}
	var b strings.Builder
	require.NoError(t, render(&b, s))
	assert.Equal(t, `acme (acme.slack.com, T0123): syncing, phase repair.
Feed live since 2026-10-10T00:30:00Z: 60 conversations current, 4 reconciling.
History back 7 days: 64 done, 0 remaining.
History back 30 days: 50 done, 14 remaining.
History back to the floor: 40 done (30 to the oldest message, 10 to the history floor), 24 remaining; frozen: 1 left_private, 3 plan_limit.
Repair after a feed outage: 6 of 64 conversations re-read.
Unjoined public channels: 40 done, 2 remaining, 5 not readable as a non-member; rescanned every 24h, oldest rescan 2026-10-09T01:00:00Z.
250000 messages stored, oldest 2025-06-01; 60 days of history (floor 2025-08-10).
Last error at 2026-10-10T01:00:00Z in history/C0123: slackapi: conversations.history: slack error ratelimited.

old (old.slack.com, T0456): disabled; run `+"`slack-cli sync enable --login old`"+` to start it.
Feed off: 2 conversations current, 0 reconciling.
History back 7 days: 2 done, 0 remaining.
History back to the floor: 2 done, 0 remaining.
Unjoined public channels: 0 done, 0 remaining, 0 not readable as a non-member; rescanned every 24h.
5 messages stored; 60 days of history.

gone (gone.slack.com, T0789): blocked; run `+"`slack-cli auth login`"+` again.
`, b.String())

	b.Reset()
	require.NoError(t, render(&b, wire.SyncStatus{}))
	assert.Equal(t, "no login\n", b.String())
}
