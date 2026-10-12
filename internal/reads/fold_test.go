package reads

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

func TestSummarizeOmittedSearchState(t *testing.T) {
	for _, state := range []string{wire.FreshCurrent, wire.FreshHydrating, wire.FreshStale, wire.FreshPartial, ""} {
		want := state
		if state == wire.FreshCurrent {
			want = ""
		}
		for _, blocks := range [][]wire.Freshness{
			{{State: state}, {State: ""}},
			{{State: ""}, {State: state}},
		} {
			assert.Equal(t, want, SummarizeFreshness(blocks).State)
		}
	}
}

func TestSummarize(t *testing.T) {
	yes, no := true, false
	block := func(id, state, oldest, newest, reconciled string, older *bool) wire.Freshness {
		return wire.Freshness{
			Scope: wire.ScopeConversation, Conversation: id, State: state, OldestTS: oldest, NewestTS: newest,
			ReconciledAt: reconciled, OlderRemaining: older,
		}
	}
	a := block("D1", wire.FreshCurrent, "100.000000", "900.000000", "2026-10-09T10:00:00Z", &no)
	b := block("G1", wire.FreshGap, "300.000000", "800.000000", "2026-10-08T10:00:00Z", &no)
	b.GapPending = true
	c := block("G2", wire.FreshHydrating, "20.000000", "950.000000", "2026-10-10T10:00:00Z", &no)
	c.HistoryFloorTS = "20.000000"

	got := SummarizeFreshness([]wire.Freshness{a, b, c})
	assert.Equal(t, wire.Freshness{
		Scope: wire.ScopeConversation, Count: 3, State: wire.FreshGap,
		OldestTS: "300.000000", NewestTS: "800.000000", ReconciledAt: "2026-10-08T10:00:00Z",
		OlderRemaining: &no, HistoryFloorTS: "20.000000", GapPending: true,
	}, got, "worst state, latest oldest, earliest newest and reconciled")

	c.OlderRemaining = nil
	none := block("G3", wire.FreshHydrating, "", "", "", nil)
	got = SummarizeFreshness([]wire.Freshness{a, none, c})
	assert.Empty(t, got.OldestTS, "a member without coverage has no bound to borrow")
	assert.Empty(t, got.NewestTS)
	assert.Empty(t, got.ReconciledAt)
	assert.Equal(t, &yes, got.OlderRemaining, "false only when every member is false")

	p1 := block("C1", wire.FreshPartial, "100.000000", "900.000000", "", &yes)
	p1.Reason, p1.PartialByDesign = "not_member", true
	p2 := p1
	p2.Conversation = "C2"
	assert.Equal(t, "not_member", SummarizeFreshness([]wire.Freshness{a, p1, p2}).Reason, "one shared reason")
	p2.Reason = "plan_limit"
	got = SummarizeFreshness([]wire.Freshness{a, p1, p2})
	assert.Equal(t, wire.FreshPartial, got.State)
	assert.Empty(t, got.Reason, "mixed partial reasons")
	assert.True(t, got.PartialByDesign)

	assert.Equal(t, a, SummarizeFreshness([]wire.Freshness{a}), "one conversation: its block as is")
}
