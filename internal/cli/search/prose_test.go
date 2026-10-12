package search

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

func msg(ts, author, text string) wire.Message {
	return wire.Message{TS: ts, Author: wire.MemberRef{ID: author, Name: map[string]string{"U1": "Ana"}[author]}, Text: text}
}

func TestRenderResults(t *testing.T) {
	opener := msg("1791158400.000100", "U1", "incident in the cluster")
	opener.ThreadTS, opener.ReplyCount = opener.TS, 5
	r := wire.SearchResult{
		Status: wire.SearchDegraded, Tiers: []string{wire.TierJoined, wire.TierUnjoined},
		Results: []wire.SearchConversation{
			{Conversation: "C1", Kind: "channel", Name: "general", Weeks: []wire.SearchWeek{{
				Week: "2026-W41", From: "2026-10-05", To: "2026-10-11",
				Days: []wire.SearchDay{{Date: "2026-10-05", Units: []wire.SearchUnit{
					{
						Kind: wire.UnitThread, ThreadTS: opener.TS, Position: wire.SearchPosition{From: 3, To: 5, Of: 6},
						Parent: &opener,
						Messages: []wire.Message{
							msg("1791158500.000100", "U2", "looking"), msg("1791158700.000100", "U2", "fixed\nby restart"),
							msg("1791158800.000100", "U1", "thanks"),
						},
					},
					{Kind: wire.UnitRun, Position: wire.SearchPosition{From: 7, To: 7, Of: 9}, Messages: []wire.Message{{
						TS: "1791160000.000100", Author: wire.MemberRef{ID: "U1", Name: "Ana"}, Text: "log attached",
						Files: []wire.File{{ID: "F1", Name: "log.txt"}},
					}}},
				}}},
			}}},
			{Conversation: "D1", Kind: "dm", Members: []wire.MemberRef{{ID: "U2", Name: "bob"}}, Weeks: []wire.SearchWeek{{
				Week: "2026-W41", From: "2026-10-05", To: "2026-10-11",
				Days: []wire.SearchDay{{Date: "2026-10-06", Units: []wire.SearchUnit{
					{Kind: wire.UnitRun, Position: wire.SearchPosition{From: 1, To: 3, Of: 3}, Messages: []wire.Message{
						msg("1791244800.000100", "U2", "restart again?"), msg("1791244900.000100", "U1", "yes"),
						msg("1791245000.000100", "U2", "ok"),
					}},
				}}},
			}}},
		},
		Footers:         []wire.SearchFooter{{Kind: wire.FooterHydrating, Count: 1, Conversations: []string{"D1"}}},
		Truncated:       true,
		Dropped:         3,
		RetrievalCapped: []string{"lexical"},
		Freshness: []wire.Freshness{
			{Scope: wire.ScopeConversation, Conversation: "C1", State: wire.FreshHydrating, OldestTS: "1700000000.000000"},
			{Scope: wire.ScopeConversation, Conversation: "D1", State: wire.FreshHydrating},
			{Scope: wire.ScopeConversation, Count: 21, State: wire.FreshHydrating, OldestTS: "1759276800.000000"},
		},
		QueryDurationMS: 7,
	}
	var buf bytes.Buffer
	require.NoError(t, render(&buf, r))
	assert.Equal(t, `# general (C1, channel)
## 2026-W41 (2026-10-05 to 2026-10-11)
### 2026-10-05
thread 1791158400.000100 · messages 3–5 of 6
parent: 1791158400.000100 Ana (U1): incident in the cluster
    [thread: 5 replies]
1791158500.000100 U2 (U2): looking
1791158700.000100 U2 (U2): fixed
    by restart
1791158800.000100 Ana (U1): thanks
run 2026-10-05 · top-level 7–7 of 9
1791160000.000100 Ana (U1): log attached
    [file F1: log.txt]

# dm with bob (D1)
## 2026-W41 (2026-10-05 to 2026-10-11)
### 2026-10-06
run 2026-10-06 · top-level 1–3 of 3
1791244800.000100 U2 (U2): restart again?
1791244900.000100 Ana (U1): yes
1791245000.000100 U2 (U2): ok

---
status: degraded
tiers: joined, unjoined
hydrating: D1 (still being fetched or indexed; matches there may be missing)
truncated: dropped 3; retrieval capped: lexical (more matches may exist: narrow with a filter)
freshness: C1 hydrating oldest_ts=1700000000.000000
freshness: D1 hydrating
freshness: 21 other conversations hydrating, stored since 2025-10-01
query: 7 ms
`, buf.String())
}

func TestRenderNoMatch(t *testing.T) {
	r := wire.SearchResult{
		Status:    wire.SearchNoMatch,
		Tiers:     []string{wire.TierMonitoring},
		Footers:   []wire.SearchFooter{{Kind: wire.FooterSyncOff, Reason: wire.ReasonLoginExpired}},
		Freshness: []wire.Freshness{{Scope: wire.ScopeLogin, State: wire.FreshStale, Reason: wire.ReasonLoginExpired, NewestTS: "1759276800.000000"}},
	}
	var buf bytes.Buffer
	require.NoError(t, render(&buf, r))
	assert.Equal(t, `0 results

---
status: no_match
tiers: monitoring
sync_off: login_expired (the archive is not updating; newer matches may be missing)
freshness: sync off (login_expired), stored up to 2025-10-01
query: 0 ms
`, buf.String())
}
