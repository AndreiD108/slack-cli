package sync

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

func TestRenderPretty(t *testing.T) {
	zone := time.FixedZone("EEST", 3*3600)
	now := time.Date(2026, 10, 10, 12, 0, 0, 0, zone)
	s := wire.SyncStatus{Logins: []wire.SyncLogin{
		{
			Login: "example-workspace", State: wire.SyncSyncing, Phase: "history",
			Tiers: wire.SyncTiers{
				Segments: []wire.SyncSegment{
					{UntilDays: 7, SyncProgress: wire.SyncProgress{Done: 30}},
					{UntilDays: 60, SyncProgress: wire.SyncProgress{Done: 10, Remaining: 20, RatePerHour: 55.4, ETASeconds: 7800}},
				},
				Unjoined: wire.SyncUnjoined{History: wire.SyncProgress{Remaining: 40}, RescanEvery: "24h"},
			},
			Feed:     wire.SyncFeed{State: wire.FeedLive, Since: "2026-10-10T06:53:00Z"},
			Messages: 5000, MessagesPerMinute: new(int64(1200)), OldestTS: "1735689600.000100",
		},
		{
			Login: "acme", State: wire.SyncSyncing, Phase: "repair",
			Tiers: wire.SyncTiers{
				Segments: []wire.SyncSegment{
					{UntilDays: 7, SyncProgress: wire.SyncProgress{Done: 23, Remaining: 7, RatePerHour: 300, ETASeconds: 40}},
					{UntilDays: 30, SyncProgress: wire.SyncProgress{Done: 20, Remaining: 10}},
					{UntilDays: 365, SyncProgress: wire.SyncProgress{Done: 30, Exhausted: 18, Capped: 12}},
				},
				Repair:   &wire.SyncProgress{Done: 12, Remaining: 18, RatePerHour: 380, ETASeconds: 2700},
				Partial:  map[string]int{"left_private": 3},
				Unjoined: wire.SyncUnjoined{History: wire.SyncProgress{Done: 40, Exhausted: 35, Capped: 5, Remaining: 2}, RescanEvery: "24h"},
			},
			Feed:     wire.SyncFeed{State: wire.FeedLive, Since: "2026-10-10T08:05:00Z", Reconciling: 4},
			Messages: 52000, MessagesPerMinute: new(int64(0)),
		},
		{
			Login: "quiet", State: wire.SyncIdle,
			Tiers: wire.SyncTiers{
				Segments: []wire.SyncSegment{
					{UntilDays: 7, SyncProgress: wire.SyncProgress{Done: 12}},
					{UntilDays: 30, SyncProgress: wire.SyncProgress{Done: 12}},
					{UntilDays: 60, SyncProgress: wire.SyncProgress{Done: 10, Remaining: 2}},
					{UntilDays: 0, SyncProgress: wire.SyncProgress{Done: 10, Exhausted: 7, Capped: 3, Remaining: 2}},
				},
				Partial: map[string]int{"plan_limit": 2, "left_private": 1},
				Unjoined: wire.SyncUnjoined{
					History: wire.SyncProgress{Done: 30}, RescanEvery: "24h", OldestRescanAt: "2026-10-09T11:40:00Z",
				},
			},
			Feed:     wire.SyncFeed{State: wire.FeedDown, Since: "2026-10-10T08:59:00Z"},
			Messages: 900, OldestTS: "1754784000.000000",
		},
		{
			Login: "due", State: wire.SyncIdle,
			Tiers: wire.SyncTiers{
				Unjoined: wire.SyncUnjoined{RescanEvery: "1h", OldestRescanAt: "2026-10-10T07:00:00Z"},
			},
			Feed: wire.SyncFeed{State: wire.FeedLive},
		},
		{Login: "old", State: wire.SyncExpired, NextStep: "run `slack-cli auth login` again"},
		{Login: "new", State: wire.SyncStarting},
	}}
	var b strings.Builder
	require.NoError(t, renderPretty(&b, s, now))
	assert.Equal(t, `example-workspace  syncing, phase history, feed live since 09:53
  7d        30 done
  60d       10 done, 20 left, ~2h10m
  unjoined  40 left
  messages  5000 (oldest 2025-01-01), ~1200/min

acme  syncing, phase repair, feed live since 11:05, reconciling 4
  repair    12 done, 18 left, ~45m
  7d        23 done, 7 left, under a minute
  30d       20 done, 10 left
  365d      30 done (12 at floor; 3 frozen: left_private)
  unjoined  40 done (5 at floor), 2 left
  messages  52000, ~0/min

quiet  idle, feed down since 11:59
  30d       12 done
  all       10 done (3 at floor; 3 frozen: 1 left_private, 2 plan_limit), 2 left
  unjoined  30 done, next rescan in 2h40m
  messages  900 (oldest 2025-08-10)

due  idle, feed live
  unjoined  0 done, rescan due
  messages  0

old  expired: run `+"`slack-cli auth login`"+` again

new  starting
`, b.String())
}

func TestRenderPrettyNoLogin(t *testing.T) {
	var b strings.Builder
	require.NoError(t, renderPretty(&b, wire.SyncStatus{}, time.Now()))
	assert.Equal(t, "no login\n", b.String())
}

func TestSpan(t *testing.T) {
	for d, want := range map[time.Duration]string{
		59 * time.Second:                               "under a minute",
		3*time.Minute + 20*time.Second:                 "3m",
		59*time.Minute + 40*time.Second:                "1h",
		2*time.Hour + 5*time.Minute:                    "2h5m",
		23*time.Hour + 59*time.Minute:                  "23h59m",
		26*time.Hour + 20*time.Minute:                  "1d2h",
		72*time.Hour + 10*time.Minute:                  "3d",
		23*time.Hour + 59*time.Minute + 45*time.Second: "1d",
	} {
		assert.Equal(t, want, span(d), d.String())
	}
	assert.Equal(t, "under a minute", estimate(40*time.Second))
	assert.Equal(t, "~45m", estimate(45*time.Minute))
}
