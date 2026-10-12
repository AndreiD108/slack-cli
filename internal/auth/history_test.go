package auth

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHistoryDaysBoundsAndFloor(t *testing.T) {
	for days, ok := range map[int64]bool{0: false, 59: false, 60: true, 365: true, 9999: true, 10000: false} {
		assert.Equal(t, ok, ValidHistoryDays(days), "%d days", days)
	}
	anchor := time.Date(2026, 10, 9, 12, 0, 0, 0, time.UTC)
	l := Login{HistoryDays: 60, HistoryAnchorAt: anchor}
	assert.Equal(t, time.Date(2026, 8, 10, 12, 0, 0, 0, time.UTC), l.HistoryFloor(), "the floor is the anchor minus the days")
	assert.True(t, (&Login{HistoryDays: 60}).HistoryFloor().IsZero(), "no anchor, no floor")
}

func TestRegistryAdoptsHistoryDefaults(t *testing.T) {
	loggedIn := time.Date(2026, 9, 1, 8, 0, 0, 0, time.UTC)
	old := testLogin("acme", "T1", "U1")
	old.LoggedInAt = loggedIn
	data, err := encodeRegistry(&Registry{Logins: []Login{old}})
	require.NoError(t, err)
	// A registry written before the history fields existed has neither.
	var raw map[string]any
	require.NoError(t, json.Unmarshal(data, &raw))
	legacy := raw["logins"].([]any)[0].(map[string]any)
	delete(legacy, "history_days")
	delete(legacy, "history_anchor_at")
	data, err = json.Marshal(raw)
	require.NoError(t, err)
	require.NotContains(t, string(data), "history_")
	reg, err := decodeRegistry(data)
	require.NoError(t, err)
	l := reg.Find("acme")
	assert.Equal(t, DefaultHistoryDays, l.HistoryDays)
	assert.Equal(t, loggedIn, l.HistoryAnchorAt, "an existing login is anchored at its login time")
	assert.Equal(t, loggedIn.Add(-60*24*time.Hour), l.HistoryFloor())

	l.HistoryDays = 59
	_, err = encodeRegistry(reg)
	require.Error(t, err, "days below the minimum are refused")
}

func TestPutKeepsTheAnchorAndSetSyncMovesTheDays(t *testing.T) {
	m := NewManager(newTestStore(t))
	start := time.Date(2026, 10, 9, 12, 0, 0, 0, time.UTC)
	now := start
	m.now = func() time.Time { return now }
	ctx := t.Context()

	first, err := m.Put(ctx, newLogin("acme", "T1", "U1", "xoxc-a"))
	require.NoError(t, err)
	assert.Equal(t, DefaultHistoryDays, first.Login.HistoryDays)
	assert.Equal(t, start.Add(-60*24*time.Hour), first.Login.HistoryFloorAt)

	sum, rev, err := m.SetSync(ctx, "acme", true, SyncSettings{HistoryDays: 365})
	require.NoError(t, err)
	assert.Equal(t, int64(365), sum.HistoryDays)
	assert.Equal(t, start.Add(-365*24*time.Hour), sum.HistoryFloorAt, "the floor moves with the days, from the same anchor")
	assert.True(t, sum.SyncEnabled)
	_, same, err := m.SetSync(ctx, "acme", true, SyncSettings{HistoryDays: 365})
	require.NoError(t, err)
	assert.Equal(t, rev, same, "the same value writes nothing")

	now = start.Add(30 * 24 * time.Hour)
	again, err := m.Put(ctx, newLogin("acme", "T1", "U1", "xoxc-b"))
	require.NoError(t, err)
	assert.True(t, again.Replaced)
	assert.Equal(t, int64(365), again.Login.HistoryDays, "re-login keeps the days")
	assert.Equal(t, start.Add(-365*24*time.Hour), again.Login.HistoryFloorAt, "re-login keeps the anchor")
	assert.Equal(t, now, again.Login.LoggedInAt)

	in := newLogin("acme", "T1", "U1", "xoxc-c")
	in.HistoryDays = 90
	third, err := m.Put(ctx, in)
	require.NoError(t, err)
	assert.Equal(t, int64(90), third.Login.HistoryDays, "re-login with a value changes the days")
	assert.Equal(t, start.Add(-90*24*time.Hour), third.Login.HistoryFloorAt)

	_, _, err = m.Remove(ctx, "acme", func(*Login) error { return nil })
	require.NoError(t, err)
	fresh, err := m.Put(ctx, newLogin("acme", "T1", "U1", "xoxc-d"))
	require.NoError(t, err)
	assert.Equal(t, now.Add(-60*24*time.Hour), fresh.Login.HistoryFloorAt, "a removed and re-created login is anchored anew")
}

func TestUnjoinedHistoryDaysOverrideTheFloorOfUnjoinedChannels(t *testing.T) {
	for days, ok := range map[int64]bool{-1: false, 0: true, 1: true, 9999: true, 10000: false} {
		assert.Equal(t, ok, ValidUnjoinedHistoryDays(days), "%d days", days)
	}
	anchor := time.Date(2026, 10, 9, 12, 0, 0, 0, time.UTC)
	days := func(n int64) time.Time { return anchor.Add(-time.Duration(n) * 24 * time.Hour) }
	inherit := History{Days: 365, AnchorAt: anchor}
	assert.Equal(t, days(365), inherit.Floor(true), "unset inherits the history days")
	assert.Equal(t, int64(365), inherit.EffectiveUnjoinedDays())
	assert.False(t, inherit.UnjoinedOff())
	assert.False(t, History{}.UnjoinedOff(), "only an explicit override of 0 turns unjoined history off")

	thirty := int64(30)
	set := History{Days: 365, UnjoinedDays: &thirty, AnchorAt: anchor}
	assert.Equal(t, days(30), set.Floor(true))
	assert.Equal(t, days(365), set.Floor(false), "member conversations keep the history days")
	zero := int64(0)
	off := History{Days: 365, UnjoinedDays: &zero, AnchorAt: anchor}
	assert.True(t, off.UnjoinedOff())
	assert.True(t, History{Days: 365, UnjoinedDays: &thirty}.Floor(true).IsZero(), "no anchor, no floor")
}

func TestSetSyncSetsKeepsAndClearsTheUnjoinedOverride(t *testing.T) {
	m := NewManager(newTestStore(t))
	start := time.Date(2026, 10, 9, 12, 0, 0, 0, time.UTC)
	m.now = func() time.Time { return start }
	ctx := t.Context()
	_, err := m.Put(ctx, newLogin("acme", "T1", "U1", "xoxc-a"))
	require.NoError(t, err)
	encoded := func() map[string]any {
		reg, err := m.Load(ctx)
		require.NoError(t, err)
		sum, err := json.Marshal(reg.Find("acme").Summary(true))
		require.NoError(t, err)
		var out map[string]any
		require.NoError(t, json.Unmarshal(sum, &out))
		return out
	}
	assert.NotContains(t, encoded(), "unjoined_history_days", "inheriting omits the override")
	assert.InDelta(t, 60, encoded()["effective_unjoined_history_days"], 0)

	zero := int64(0)
	sum, rev, err := m.SetSync(ctx, "acme", true, SyncSettings{HistoryDays: 365, UnjoinedHistoryDays: &zero})
	require.NoError(t, err)
	require.NotNil(t, sum.UnjoinedHistoryDays)
	assert.Equal(t, int64(0), *sum.UnjoinedHistoryDays)
	assert.Equal(t, int64(0), sum.EffectiveUnjoinedHistoryDays)
	assert.InDelta(t, 0, encoded()["unjoined_history_days"], 0, "a set 0 is reported, not omitted")
	_, same, err := m.SetSync(ctx, "acme", true, SyncSettings{UnjoinedHistoryDays: &zero})
	require.NoError(t, err)
	assert.Equal(t, rev, same, "the same override writes nothing")
	sum, _, err = m.SetSync(ctx, "acme", true, SyncSettings{HistoryDays: 400})
	require.NoError(t, err)
	assert.Equal(t, int64(0), *sum.UnjoinedHistoryDays, "omitting the override keeps it")

	again, err := m.Put(ctx, newLogin("acme", "T1", "U1", "xoxc-b"))
	require.NoError(t, err)
	require.NotNil(t, again.Login.UnjoinedHistoryDays, "re-login keeps the override")

	sum, _, err = m.SetSync(ctx, "acme", true, SyncSettings{ClearUnjoinedHistoryDays: true})
	require.NoError(t, err)
	assert.Nil(t, sum.UnjoinedHistoryDays)
	assert.Equal(t, int64(400), sum.EffectiveUnjoinedHistoryDays, "cleared, unjoined channels inherit the history days")

	reg, err := m.Load(ctx)
	require.NoError(t, err)
	bad := int64(10000)
	reg.Find("acme").UnjoinedHistoryDays = &bad
	_, err = encodeRegistry(reg)
	require.Error(t, err, "an override out of bounds is refused")
}
