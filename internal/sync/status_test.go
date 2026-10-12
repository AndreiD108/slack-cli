package sync

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	authreg "github.com/AndreiD108/slack-cli/internal/auth"
	"github.com/AndreiD108/slack-cli/internal/coverage"
	"github.com/AndreiD108/slack-cli/internal/fakeslack"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

func TestTiersCountMemberStagesAndPartial(t *testing.T) {
	row := func(kind string, joined bool, state coverage.State, exhausted bool, oldest, reason string) coverage.Listed {
		return coverage.Listed{
			Row:  coverage.Row{State: state, HistoryExhausted: exhausted, OldestTS: oldest, Reason: reason},
			Kind: kind, Joined: joined,
		}
	}
	tiers, oldest := tiers([]coverage.Listed{
		row("channel", true, coverage.Hydrating, false, "", ""),
		row("dm", true, coverage.Stale, false, "1700000300.000000", ""),
		row("private", true, coverage.Stale, true, "1700000100.000000", ""),
		row("channel", true, coverage.Partial, true, "1700000200.000000", coverage.ReasonPlanLimit),
		row("channel", false, coverage.Stale, false, "", ""),
		row("channel", false, coverage.Partial, false, "", coverage.ReasonNotMember),
		row("private", false, coverage.Partial, false, "", "left_private"),
	}, authreg.History{})
	assert.Equal(t, wire.SyncProgress{Done: 3, Remaining: 1}, tiers.Window)
	assert.Equal(t, wire.SyncProgress{Done: 2, Exhausted: 2, Remaining: 2}, tiers.Full)
	assert.Equal(t, wire.SyncUnjoined{History: wire.SyncProgress{Remaining: 1}, NotMember: 1}, tiers.Unjoined)
	assert.Equal(t, map[string]int{coverage.ReasonPlanLimit: 1, "left_private": 1}, tiers.Partial)
	assert.Equal(t, "1700000100.000000", oldest)
}

func TestTiersJudgeCappedRowsAgainstTheCurrentFloor(t *testing.T) {
	const (
		older = "1690000000.000000"
		floor = "1700000000.000000"
		newer = "1710000000.000000"
	)
	capped := func(joined bool) coverage.Listed {
		return coverage.Listed{
			Row:  coverage.Row{State: coverage.Stale, HistoryExhausted: true, HistoryCapped: true, OldestTS: floor, NewestTS: newer},
			Kind: "channel", Joined: joined,
		}
	}
	exhausted := coverage.Listed{
		Row:  coverage.Row{State: coverage.Stale, HistoryExhausted: true, OldestTS: newer, NewestTS: newer},
		Kind: "channel", Joined: true,
	}
	rows := []coverage.Listed{capped(true), capped(false), exhausted}
	for _, tc := range []struct {
		name     string
		floor    string
		full     wire.SyncProgress
		unjoined wire.SyncProgress
	}{
		{"at the floor", floor, wire.SyncProgress{Done: 2, Exhausted: 1, Capped: 1}, wire.SyncProgress{Done: 1, Capped: 1}},
		{"floor lowered", newer, wire.SyncProgress{Done: 2, Exhausted: 1, Capped: 1}, wire.SyncProgress{Done: 1, Capped: 1}},
		{"floor raised", older, wire.SyncProgress{Done: 1, Exhausted: 1, Remaining: 1}, wire.SyncProgress{Remaining: 1}},
		{"no floor", "", wire.SyncProgress{Done: 2, Exhausted: 1, Capped: 1}, wire.SyncProgress{Done: 1, Capped: 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, _ := tiers(rows, floorAt(tc.floor))
			assert.Equal(t, tc.full, got.Full)
			assert.Equal(t, tc.unjoined, got.Unjoined.History)
		})
	}
}

func TestTiersFollowARaisedFloorThroughReopenAndRecap(t *testing.T) {
	e := capEnv(t, days(60))
	created := e.now.Add(-days(400)).Unix()
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C1", Kind: "channel", Member: true, Created: created})
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C2", Kind: "channel", Member: true, Created: created})
	e.postSpread("C1", testUser, 10, days(29), 0)
	e.postSpread("C1", testUser, 100, days(400), days(61))
	e.postSpread("C2", testUser, 10, days(29), 0)
	e.run(2)
	full := func() (wire.SyncProgress, int) {
		t.Helper()
		rows, err := coverage.List(t.Context(), e.store.Reader(), testTeam)
		require.NoError(t, err)
		c := e.crawl(1)
		got, _ := tiers(rows, c.login.History())
		return got.Full, len(c.planHistory(rows))
	}
	got, planned := full()
	assert.Equal(t, wire.SyncProgress{Done: 2, Exhausted: 1, Capped: 1}, got)
	assert.Zero(t, planned)

	e.login.setFloor(e.now.Add(-days(120)))
	got, planned = full()
	assert.Equal(t, wire.SyncProgress{Done: 1, Exhausted: 1, Remaining: 1}, got, "C1 stopped at the old floor: pending")
	assert.Equal(t, got.Remaining, planned, "the counts agree with the planner")

	e.run(2)
	require.True(t, e.coverage("C1").HistoryCapped)
	got, planned = full()
	assert.Equal(t, wire.SyncProgress{Done: 2, Exhausted: 1, Capped: 1}, got, "re-capped at the new floor: done again")
	assert.Zero(t, planned)
}
