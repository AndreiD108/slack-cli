package reads

import (
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// SummarizeFreshness folds the hydrating blocks of queried conversations with
// no result in one block whose oldest_ts holds for every member: the latest
// of theirs, absent when one has none. A single block is returned as is.
func SummarizeFreshness(blocks []wire.Freshness) wire.Freshness {
	if len(blocks) == 1 {
		return blocks[0]
	}
	out := wire.Freshness{Scope: wire.ScopeConversation, Count: len(blocks), State: wire.FreshHydrating, OldestTS: blocks[0].OldestTS}
	for _, b := range blocks[1:] {
		if out.OldestTS == "" || b.OldestTS == "" {
			out.OldestTS = ""
		} else if store.CompareTS(b.OldestTS, out.OldestTS) > 0 {
			out.OldestTS = b.OldestTS
		}
	}
	return out
}
