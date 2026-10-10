package reads

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/store"
)

func anchors(items []wire.Message) []string {
	var out []string
	for _, m := range items {
		if m.Anchor {
			out = append(out, m.TS)
		}
	}
	return out
}

func TestHistoryRepliesInterleavesRepliesAndFlagsPendingThreads(t *testing.T) {
	r, s := threaded(t)
	ctx := t.Context()
	write(t, r.Store, func(tx *store.TeamTx) error {
		for _, m := range []store.Message{
			{Conversation: "C1", TS: ts(2), ThreadTS: ts(2), User: "U2", Text: "message 2", ReplyCount: 1, LatestReply: ts(12)},
			{Conversation: "C1", TS: ts(12), ThreadTS: ts(2), User: "U1", Text: "late reply to 2"},
		} {
			if _, err := tx.WriteMessage(m, nil, nil); err != nil {
				return err
			}
		}
		return tx.SetCheckpoint("C1", store.RepliesCheckpoint(ts(2)), ts(12))
	})

	window := wire.HistoryQuery{Conversation: "C1", Since: ts(9), Until: ts(12), Limit: 10}
	plain, err := r.History(ctx, s, window)
	require.NoError(t, err)
	assert.Equal(t, []string{ts(10)}, ids(plain.Items, msgTS), "plain history: only the broadcast reply")

	window.Replies = true
	all, err := r.History(ctx, s, window)
	require.NoError(t, err)
	assert.Equal(t, []string{ts(12), ts(11), ts(10), ts(9)}, ids(all.Items, msgTS),
		"replies by their own ts, the one under the older parent 2 included")
	require.Len(t, all.Freshness, 2, "conversation block, then thread 8 only: thread 2 has every reply")
	assert.Equal(t, wire.ScopeConversation, all.Freshness[0].Scope)
	assert.Equal(t, wire.Freshness{
		Scope: wire.ScopeThread, Conversation: "C1", ThreadTS: ts(8), State: all.Freshness[0].State, RepliesPending: true,
	}, all.Freshness[1])

	window.Since, window.Until = ts(3), ts(5)
	none, err := r.History(ctx, s, window)
	require.NoError(t, err)
	assert.Len(t, none.Freshness, 1, "no replies on the page: the conversation block only")

	repliesPage, err := r.History(ctx, s, wire.HistoryQuery{Conversation: "C1", Limit: 1, Replies: true})
	require.NoError(t, err)
	plainPage, err := r.History(ctx, s, wire.HistoryQuery{Conversation: "C1", Limit: 1})
	require.NoError(t, err)
	_, err = r.History(ctx, s, wire.HistoryQuery{Conversation: "C1", Limit: 1, Cursor: repliesPage.NextCursor})
	assert.Equal(t, failure.Usage, failure.From(err).Class, "a --replies cursor is refused by plain history")
	assert.Contains(t, failure.From(err).Message, "messages history --replies")
	_, err = r.History(ctx, s, wire.HistoryQuery{Conversation: "C1", Limit: 1, Cursor: plainPage.NextCursor, Replies: true})
	assert.Equal(t, failure.Usage, failure.From(err).Class, "a plain cursor is refused by --replies")
	next, err := r.History(ctx, s, wire.HistoryQuery{Conversation: "C1", Limit: 1, Cursor: repliesPage.NextCursor, Replies: true})
	require.NoError(t, err)
	assert.Equal(t, []string{ts(11)}, ids(next.Items, msgTS), "the --replies cursor pages on through replies")
}

func TestAroundAReplyWalksItsThread(t *testing.T) {
	r, s := threaded(t)
	got, err := r.Around(t.Context(), s, wire.AroundQuery{Conversation: "C1", TS: ts(10), Before: 5, After: 5})
	require.NoError(t, err)
	assert.Equal(t, wire.ContainerThread, got.Container)
	assert.Equal(t, ts(8), got.ThreadTS)
	assert.Equal(t, []string{ts(8), ts(9), ts(10), ts(11)}, ids(got.Items, msgTS), "parent first, oldest first")
	assert.Equal(t, []string{ts(10)}, anchors(got.Items))
	assert.Equal(t, 2, got.Before, "found, not asked")
	assert.Equal(t, 1, got.After)
	require.Len(t, got.Freshness, 1)
	assert.Equal(t, wire.ScopeThread, got.Freshness[0].Scope)
	assert.Equal(t, ts(8), got.Freshness[0].ThreadTS)
	assert.True(t, got.Freshness[0].RepliesPending, "no replies checkpoint yet")
}

func TestAroundATopLevelMessageWalksTheTopLevel(t *testing.T) {
	r, s := threaded(t)
	got, err := r.Around(t.Context(), s, wire.AroundQuery{Conversation: "C1", TS: ts(6), Before: 2, After: 5})
	require.NoError(t, err)
	assert.Equal(t, wire.ContainerTopLevel, got.Container)
	assert.Empty(t, got.ThreadTS)
	assert.Equal(t, []string{ts(4), ts(5), ts(6), ts(8), ts(10)}, ids(got.Items, msgTS),
		"deleted 7 and plain replies left out; the broadcast reply 10 is top level")
	assert.Equal(t, []string{ts(6)}, anchors(got.Items))
	assert.Equal(t, 2, got.Before)
	assert.Equal(t, 2, got.After, "the newer edge is visible in the count")
	require.Len(t, got.Freshness, 1)
	assert.Equal(t, wire.ScopeConversation, got.Freshness[0].Scope)

	parent, err := r.Around(t.Context(), s, wire.AroundQuery{Conversation: "C1", TS: ts(8), Before: 0, After: 0})
	require.NoError(t, err)
	assert.Equal(t, wire.ContainerTopLevel, parent.Container, "a thread parent is top level")
	assert.Equal(t, []string{ts(8)}, ids(parent.Items, msgTS))

	for _, missing := range []string{ts(7), ts(30)} {
		_, err := r.Around(t.Context(), s, wire.AroundQuery{Conversation: "C1", TS: missing, Before: 5, After: 5})
		f := failure.From(err)
		assert.Equal(t, failure.NotFound, f.Class, "a tombstone counts as not stored")
		assert.Contains(t, f.NextStep, "slack-cli messages history C1")
	}
}
