package wire

import (
	"encoding/base64"
	"encoding/json"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/failure"
)

func TestCursorFormatIsPinned(t *testing.T) {
	c := Cursor{Command: CommandMessagesHistory, Scope: "C1", After: "1712345678.000100", Dir: CursorOlder}
	raw, err := base64.RawURLEncoding.DecodeString(c.Encode())
	require.NoError(t, err)
	assert.JSONEq(t, `{"c":"messages history","s":"C1","k":"1712345678.000100","d":"older"}`, string(raw))

	got, err := DecodeCursor(c.Encode(), CommandMessagesHistory, "C1")
	require.NoError(t, err)
	assert.Equal(t, c, got)

	list := Cursor{Command: CommandConversationsList, After: "", ID: "D1", Dir: CursorNext}
	got, err = DecodeCursor(list.Encode(), CommandConversationsList, "")
	require.NoError(t, err, "an empty sort key (a DM) is a valid boundary when the id is set")
	assert.Equal(t, list, got)
}

func TestCursorRejectsAnotherCommandScopeOrGarbage(t *testing.T) {
	history := Cursor{Command: CommandMessagesHistory, Scope: "C1", After: "1.000001", Dir: CursorOlder}.Encode()
	for name, tc := range map[string]struct{ cursor, command, scope string }{
		"other command": {history, CommandThreadsReplies, "C1"},
		"other scope":   {history, CommandMessagesHistory, "C2"},
		"not base64":    {"%%%", CommandMessagesHistory, "C1"},
		"not json":      {base64.RawURLEncoding.EncodeToString([]byte("nope")), CommandMessagesHistory, "C1"},
		"no boundary":   {Cursor{Command: CommandMessagesHistory, Scope: "C1"}.Encode(), CommandMessagesHistory, "C1"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := DecodeCursor(tc.cursor, tc.command, tc.scope)
			f := failure.From(err)
			assert.Equal(t, failure.Usage, f.Class)
			assert.Contains(t, f.NextStep, "without --cursor")
		})
	}
}

func TestCursorMismatchDoesNotExposeContents(t *testing.T) {
	for _, scope := range []string{
		"synthetic-filter-digest",
		`{"Identity":{"ArchiveID":"synthetic-archive","Epoch":"synthetic-epoch"},"Generation":"synthetic-generation"}`,
	} {
		c := Cursor{Command: "inbox ack", Scope: scope, After: "synthetic-boundary", ID: "synthetic-batch", Dir: CursorNext}
		_, err := DecodeCursor(c.Encode(), CommandMessagesList, "other-scope")
		require.Error(t, err)
		f := failure.From(err)
		assert.Equal(t, failure.Usage, f.Class)
		raw, err := json.Marshal(f)
		require.NoError(t, err)
		for _, internal := range []string{"inbox ack", "synthetic-"} {
			assert.NotContains(t, string(raw), internal)
		}
	}
}

func TestQueriesRoundTrip(t *testing.T) {
	yes, no := true, false
	conv := ConversationsQuery{Kinds: []string{KindChannel, KindDM}, Joined: &yes, Archived: &no, NameContains: "eng", Limit: 5, Cursor: "x"}
	gotConv, err := ParseConversationsQuery(conv.Values())
	require.NoError(t, err)
	assert.Equal(t, conv, gotConv)

	mem := MembersQuery{NameContains: "an", Deleted: &no, Bot: &yes, Limit: 7, Cursor: "y"}
	gotMem, err := ParseMembersQuery(mem.Values())
	require.NoError(t, err)
	assert.Equal(t, mem, gotMem)

	hist := HistoryQuery{Conversation: "C1", Since: "1.000000", Until: "2.000000", Limit: 9, Cursor: "z"}
	gotHist, err := ParseHistoryQuery(hist.Values())
	require.NoError(t, err)
	assert.Equal(t, hist, gotHist)

	rep := RepliesQuery{Conversation: "C1", ThreadTS: "1.000000", Limit: 3}
	gotRep, err := ParseRepliesQuery(rep.Values())
	require.NoError(t, err)
	assert.Equal(t, rep, gotRep)
}

func TestQueryDefaultsAndRejections(t *testing.T) {
	q, err := ParseConversationsQuery(url.Values{})
	require.NoError(t, err)
	assert.Equal(t, DefaultDirectoryLimit, q.Limit)
	assert.Nil(t, q.Joined, "absent booleans do not filter")
	h, err := ParseHistoryQuery(url.Values{"conversation": {"C1"}})
	require.NoError(t, err)
	assert.Equal(t, DefaultHistoryLimit, h.Limit)
	r, err := ParseRepliesQuery(url.Values{"conversation": {"C1"}, "thread_ts": {"1.0"}})
	require.NoError(t, err)
	assert.Equal(t, DefaultRepliesLimit, r.Limit)

	for name, parse := range map[string]func() error{
		"limit zero":      func() error { _, err := ParseMembersQuery(url.Values{"limit": {"0"}}); return err },
		"limit over max":  func() error { _, err := ParseMembersQuery(url.Values{"limit": {"1001"}}); return err },
		"bad kind":        func() error { _, err := ParseConversationsQuery(url.Values{"kind": {"group"}}); return err },
		"bad bool":        func() error { _, err := ParseMembersQuery(url.Values{"bot": {"maybe"}}); return err },
		"no conversation": func() error { _, err := ParseHistoryQuery(url.Values{}); return err },
		"no thread_ts":    func() error { _, err := ParseRepliesQuery(url.Values{"conversation": {"C1"}}); return err },
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, failure.Usage, failure.From(parse()).Class)
		})
	}
}

func TestFreshnessFieldNamesArePinned(t *testing.T) {
	older := true
	b, err := json.Marshal(Freshness{
		Scope: ScopeThread, Conversation: "C1", Count: 2, ThreadTS: "1.0", State: FreshPartial, Reason: "plan_limit",
		OldestTS: "1.0", OlderRemaining: &older, HistoryFloorTS: "1.0", NewestTS: "2.0", ReconciledAt: "2026-01-01T00:00:00Z",
		GapPending: true, PartialByDesign: true,
		RescannedAt: "2026-01-02T00:00:00Z", RepliesPending: true, ListedAt: "2026-01-03T00:00:00Z",
	})
	require.NoError(t, err)
	assert.JSONEq(t, `{"scope":"thread","conversation":"C1","count":2,"thread_ts":"1.0","state":"partial","reason":"plan_limit",
		"oldest_ts":"1.0","older_remaining":true,"history_floor_ts":"1.0","newest_ts":"2.0","reconciled_at":"2026-01-01T00:00:00Z",
		"gap_pending":true,"partial_by_design":true,
		"rescanned_at":"2026-01-02T00:00:00Z","replies_pending":true,"listed_at":"2026-01-03T00:00:00Z"}`, string(b))
}
