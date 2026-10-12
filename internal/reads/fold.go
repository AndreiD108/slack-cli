package reads

import (
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// stateRank orders freshness states from least to most trust lost.
var stateRank = map[string]int{
	wire.FreshCurrent: 0, "": 1, wire.FreshHydrating: 2, wire.FreshStale: 3, wire.FreshGap: 4, wire.FreshPartial: 5,
}

// SummarizeFreshness folds the conversation blocks of queried conversations with no
// result in one block, each field chosen so that it holds for every member.
// A single block is returned as is.
func SummarizeFreshness(blocks []wire.Freshness) wire.Freshness {
	if len(blocks) == 1 {
		return blocks[0]
	}
	first := blocks[0]
	out := wire.Freshness{
		Scope: wire.ScopeConversation, Count: len(blocks), State: first.State,
		OldestTS: first.OldestTS, NewestTS: first.NewestTS, ReconciledAt: first.ReconciledAt,
	}
	older := false
	reasons := map[string]bool{}
	for _, b := range blocks {
		if stateRank[b.State] > stateRank[out.State] {
			out.State = b.State
		}
		if b.State == wire.FreshPartial {
			reasons[b.Reason] = true
		}
		out.OldestTS = bound(out.OldestTS, b.OldestTS, 1)
		out.NewestTS = bound(out.NewestTS, b.NewestTS, -1)
		if out.ReconciledAt == "" || b.ReconciledAt == "" {
			out.ReconciledAt = ""
		} else {
			out.ReconciledAt = min(out.ReconciledAt, b.ReconciledAt) // RFC 3339 UTC: text order is time order
		}
		if store.CompareTS(b.HistoryFloorTS, out.HistoryFloorTS) > 0 {
			out.HistoryFloorTS = b.HistoryFloorTS
		}
		older = older || b.OlderRemaining == nil || *b.OlderRemaining
		out.GapPending = out.GapPending || b.GapPending
		out.PartialByDesign = out.PartialByDesign || b.PartialByDesign
	}
	out.OlderRemaining = &older
	if out.State == wire.FreshPartial && len(reasons) == 1 {
		for r := range reasons {
			out.Reason = r
		}
	}
	return out
}

// bound keeps the later ts of a and b (dir 1) or the earlier (dir -1); ""
// when either has none.
func bound(a, b string, dir int) string {
	if a == "" || b == "" {
		return ""
	}
	if store.CompareTS(b, a)*dir > 0 {
		return b
	}
	return a
}
