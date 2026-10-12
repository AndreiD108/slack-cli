package reads

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

func TestSummarize(t *testing.T) {
	block := func(id, oldest string) wire.Freshness {
		return wire.Freshness{Scope: wire.ScopeConversation, Conversation: id, State: wire.FreshHydrating, OldestTS: oldest}
	}
	a, b, c := block("D1", "100.000000"), block("G1", "300.000000"), block("G2", "20.000000")
	assert.Equal(t, wire.Freshness{Scope: wire.ScopeConversation, Count: 3, State: wire.FreshHydrating, OldestTS: "300.000000"},
		SummarizeFreshness([]wire.Freshness{a, b, c}), "the latest oldest_ts holds for every member")
	assert.Empty(t, SummarizeFreshness([]wire.Freshness{a, block("G3", ""), c}).OldestTS, "a member with nothing stored has no bound")
	assert.Equal(t, a, SummarizeFreshness([]wire.Freshness{a}), "one conversation: its block as is")
}
