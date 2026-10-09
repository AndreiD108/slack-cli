package search

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

func msg(ts, author, text string) wire.SearchMessage {
	return wire.SearchMessage{TS: ts, Author: wire.MemberRef{ID: author, Name: map[string]string{"U1": "Ana"}[author]}, Text: text}
}

func TestRenderResults(t *testing.T) {
	older := false
	opener := msg("1791158400.000100", "U1", "incident in the cluster")
	opener.ThreadTS, opener.ReplyCount = opener.TS, 5
	r := wire.SearchResult{
		Status: wire.SearchDegraded,
		Results: []wire.SearchConversation{
			{Conversation: "C1", Kind: "channel", Name: "general", Weeks: []wire.SearchWeek{{
				Week: "2026-W41", From: "2026-10-05", To: "2026-10-11",
				Days: []wire.SearchDay{{Date: "2026-10-05", Units: []wire.SearchUnit{
					{
						Kind: wire.UnitThread, ThreadTS: opener.TS,
						Messages: []wire.SearchMessage{opener, msg("1791158700.000100", "U2", "fixed\nby restart")},
						Padding: &wire.SearchPadding{
							Before: []wire.SearchMessage{msg("1791158500.000100", "U2", "looking")},
							After:  []wire.SearchMessage{msg("1791158800.000100", "U1", "thanks")},
						},
					},
					{Kind: wire.UnitRun, Messages: []wire.SearchMessage{{
						TS: "1791160000.000100", Author: wire.MemberRef{ID: "U1", Name: "Ana"}, Text: "log attached",
						Files: []wire.File{{ID: "F1", Name: "log.txt"}},
					}}},
				}}},
			}}},
			{Conversation: "D1", Kind: "dm", Members: []wire.MemberRef{{ID: "U2", Name: "bob"}}, Weeks: []wire.SearchWeek{{
				Week: "2026-W41", From: "2026-10-05", To: "2026-10-11",
				Days: []wire.SearchDay{{Date: "2026-10-06", Units: []wire.SearchUnit{
					{Kind: wire.UnitRun, Messages: []wire.SearchMessage{msg("1791244800.000100", "U2", "restart again?")}},
				}}},
			}}},
		},
		Footers:         []wire.SearchFooter{{Kind: wire.FooterHydrating, Conversations: []string{"D1"}}},
		Truncated:       true,
		Dropped:         3,
		RetrievalCapped: []string{"lexical"},
		Freshness: []wire.Freshness{
			{Scope: wire.ScopeConversation, Conversation: "C1", State: wire.FreshCurrent, OldestTS: "1700000000.000000", OlderRemaining: &older},
			{Scope: wire.ScopeConversation, Conversation: "D1", State: wire.FreshHydrating},
		},
		QueryDurationMS: 7,
	}
	var buf bytes.Buffer
	require.NoError(t, render(&buf, r))
	assert.Equal(t, `# general (C1, channel)
## 2026-W41 (2026-10-05 to 2026-10-11)
### 2026-10-05
thread 1791158400.000100
> 1791158400.000100 Ana (U1): incident in the cluster
    [thread: 5 replies]
· 1791158500.000100 U2 (U2): looking
> 1791158700.000100 U2 (U2): fixed
    by restart
· 1791158800.000100 Ana (U1): thanks
run
> 1791160000.000100 Ana (U1): log attached
    [file F1: log.txt]

# dm with bob (D1)
## 2026-W41 (2026-10-05 to 2026-10-11)
### 2026-10-06
run
> 1791244800.000100 U2 (U2): restart again?

---
status: degraded
hydrating: D1 (not current or still being indexed; matches there may be missing)
truncated: dropped 3; retrieval capped: lexical (more matches may exist: pass a larger --limit or a tighter filter)
freshness: C1 current oldest_ts=1700000000.000000 older_remaining=false
freshness: D1 hydrating
query: 7 ms
`, buf.String())
}

func TestRenderNoMatch(t *testing.T) {
	r := wire.SearchResult{
		Status:    wire.SearchNoMatch,
		Footers:   []wire.SearchFooter{{Kind: wire.FooterGap, Conversations: []string{"C2"}}},
		Gaps:      []wire.SearchGap{{Conversation: "C2", From: "1", To: "2"}},
		Freshness: []wire.Freshness{{Conversation: "C2", State: wire.FreshPartial, Reason: "not_member", PartialByDesign: true}},
	}
	var buf bytes.Buffer
	require.NoError(t, render(&buf, r))
	assert.Equal(t, `0 results

---
status: no_match
gap: C2 1 to 2 (edits and deletes in this range may be missing)
freshness: C2 partial (not_member) unjoined
query: 0 ms
`, buf.String())
}
