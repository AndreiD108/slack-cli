package index

import (
	"context"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/AndreiD108/slack-cli/internal/foreground"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPendingUserLookupUsesBothIndexKeys(t *testing.T) {
	f := newFixture(t)
	rows, err := f.st.Reader().QueryContext(t.Context(), "EXPLAIN QUERY PLAN "+pendingConversations, team)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	keyed := false
	for rows.Next() {
		var id, parent, unused int
		var detail string
		require.NoError(t, rows.Scan(&id, &parent, &unused, &detail))
		if strings.Contains(detail, "chunk_users_user") {
			keyed = strings.Contains(detail, "team_id=? AND user_id=?")
		}
	}
	require.NoError(t, rows.Err())
	assert.True(t, keyed, "pending users must not scan every user's chunks in the team")
}

func TestIndexerPausePreservesQueueAndDoesNotHoldWriter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t)
		f.add(post("C1", ts(1), "U1", "first message"))
		g := new(foreground.Gate)
		release := g.Begin(t.Context())
		defer release()
		ctx, cancel := context.WithCancel(g.Background(t.Context()))
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- f.ix.Drain(ctx) }()
		synctest.Wait()
		require.Empty(t, done)
		assert.Positive(t, f.count("SELECT COUNT(*) FROM pending_changes"))
		assert.Zero(t, f.count("SELECT COUNT(*) FROM chunks"))
		f.add(post("C1", ts(2), "U2", "live message while paused"))
		cancel()
		require.ErrorIs(t, <-done, context.Canceled)
		assert.Positive(t, f.count("SELECT COUNT(*) FROM pending_changes"))
		release()
		f.drain()
		f.requireCovered()
	})
}

func TestRebuildTimelinePagesPastEmptyMessages(t *testing.T) {
	f := newFixture(t)
	for i := 1; i <= 1002; i++ {
		text := "message"
		if i == 1000 {
			text = ""
		}
		f.add(post("C1", ts(i), "U1", text))
	}
	l := &loader{db: f.st.Reader(), team: team, conv: "C1", names: names{}}
	msgs, err := l.timelineAll(t.Context())
	require.NoError(t, err)
	require.Len(t, msgs, 1001)
	assert.Equal(t, ts(1), msgs[0].TS)
	assert.Equal(t, ts(1001), msgs[999].TS)
	assert.Equal(t, ts(1002), msgs[1000].TS)
}

func TestMemberReaderFiltersBeforeRendering(t *testing.T) {
	f := newFixture(t)
	f.add(post("C1", ts(1), "U1", "first message"), post("C1", ts(2), "U2", "second message"))
	f.drain()
	var ids []int64
	for _, row := range f.chunks("C1") {
		ids = append(ids, row.ID)
	}
	require.NotEmpty(t, ids)
	var reader MemberReader
	eligible := func(m Member) bool { return m.Author == "U1" }
	got, err := reader.Members(t.Context(), f.st.Reader(), team, ids, eligible)
	require.NoError(t, err)
	require.NotEmpty(t, got)
	assert.Contains(t, reader.text, memberKey{"C1", ts(1)})
	assert.NotContains(t, reader.text, memberKey{"C1", ts(2)})
	again, err := reader.Members(t.Context(), f.st.Reader(), team, ids, eligible)
	require.NoError(t, err)
	assert.Equal(t, got, again)
	assert.Len(t, reader.text, 1)
}
