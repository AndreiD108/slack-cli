package index

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/search/chunker"
	"github.com/AndreiD108/slack-cli/internal/store"
)

func TestChunksEveryMessageWithMetadata(t *testing.T) {
	f := newFixture(t)
	f.add(
		post("C1", ts(1), "U1", "hello <@U2>"),
		post("C1", ts(2), "U2", "thread opener"),
		reply("C1", ts(2), ts(3), "U1", "first reply"),
		post("D1", ts(4), "U2", "direct note"),
		post("C2", ts(5), "", "bot text"),
	)
	f.drain()
	f.requireCovered()

	c1 := f.chunks("C1")
	require.Len(t, c1, 2)
	timeline := c1["timeline/"+ts(1)+"/0"]
	assert.Equal(t, "@Ana: hello @Robert", timeline.Text, "mentions and authors resolve to names")
	thread := c1["thread/"+ts(2)+"/0"]
	assert.Equal(t, "@Robert: thread opener\n@Ana: first reply", thread.Text)
	assert.Equal(t, ts(2)+":2,"+ts(3)+":1", thread.Members, "revisions as built; the parent was bumped by the reply")
	assert.Equal(t, "unjoined", f.chunks("C2")["timeline/"+ts(5)+"/0"].Tier)
	assert.Equal(t, "@unknown: bot text", f.chunks("C2")["timeline/"+ts(5)+"/0"].Text)

	var kind, threadTS, authors string
	require.NoError(t, f.st.Reader().QueryRowContext(t.Context(), `SELECT conversation_kind, COALESCE(thread_ts, ''),
		author_ids FROM chunks WHERE id = ?`, thread.ID).Scan(&kind, &threadTS, &authors))
	assert.Equal(t, "channel", kind)
	assert.Equal(t, ts(2), threadTS)
	assert.JSONEq(t, `["U2","U1"]`, authors)

	backlog := f.takeBacklog()
	assert.Len(t, backlog, 4, "one add per new chunk")
	for _, b := range backlog {
		assert.Equal(t, "add", b.Op)
		assert.NotEmpty(t, b.Hash)
	}
	f.requireMatchesRebuild("C1")
}

func TestEditRechunksOneThreadOnly(t *testing.T) {
	f := newFixture(t)
	f.add(
		post("C1", ts(1), "U1", "alpha"),
		post("C1", ts(2), "U1", "thread a"),
		reply("C1", ts(2), ts(3), "U2", "reply a"),
		post("C1", ts(4), "U1", "thread b"),
		reply("C1", ts(4), ts(5), "U2", "reply b"),
		post("C1", ts(6), "U1", "omega"),
	)
	f.drain()
	before := f.chunks("C1")
	f.takeBacklog()

	f.write(func(tx *store.TeamTx) error {
		m := reply("C1", ts(2), ts(3), "U2", "reply a, edited")
		m.EditedTS = ts(9)
		_, err := tx.UpsertMessage(m)
		return err
	})
	f.drain()
	after := f.chunks("C1")
	changed := after["thread/"+ts(2)+"/0"]
	assert.Equal(t, before["thread/"+ts(2)+"/0"].ID, changed.ID, "the chunk keeps its id")
	assert.Contains(t, changed.Text, "reply a, edited")
	for k, c := range after {
		if k != "thread/"+ts(2)+"/0" {
			assert.Equal(t, before[k], c, k)
		}
	}
	assert.Equal(t, []backlogRow{{ChunkID: changed.ID, Hash: changed.Hash, Op: "add"}}, f.takeBacklog())
}

func TestDeleteAndEmptiedThreadQueueRemovals(t *testing.T) {
	f := newFixture(t)
	f.add(post("C1", ts(1), "U1", words(150)), reply("C1", ts(1), ts(2), "U2", "only reply"))
	f.drain()
	thread := f.chunks("C1")["thread/"+ts(1)+"/0"]
	f.takeBacklog()

	f.write(func(tx *store.TeamTx) error {
		if _, err := tx.DeleteMessage("C1", ts(1), ""); err != nil {
			return err
		}
		_, err := tx.DeleteMessage("C1", ts(2), "")
		return err
	})
	f.drain()
	assert.Empty(t, f.chunks("C1"))
	assert.Equal(t, []backlogRow{{ChunkID: thread.ID, Op: "remove"}}, f.takeBacklog())
	f.requireCovered()
}

func TestParentLeavesTheTimelineWhenItGainsAReply(t *testing.T) {
	f := newFixture(t)
	f.add(post("C1", ts(1), "U1", "short one"), post("C1", ts(2), "U2", "short two"))
	f.drain()
	require.Len(t, f.chunks("C1"), 2, "two timeline seeds, each grown into the other")

	f.add(reply("C1", ts(2), ts(3), "U1", "a reply"))
	f.drain()
	got := f.chunks("C1")
	assert.Equal(t, []string{"thread/" + ts(2) + "/0", "timeline/" + ts(1) + "/0"}, keys(got))
	assert.Equal(t, "@Ana: short one", got["timeline/"+ts(1)+"/0"].Text, "the parent left the timeline")
	f.requireMatchesRebuild("C1")
}

func TestNeighbouringSeedsKeepDistinctIdentities(t *testing.T) {
	f := newFixture(t)
	f.add(post("C1", ts(1), "U1", "one"), post("C1", ts(2), "U1", "two"), post("C1", ts(3), "U2", words(50)))
	f.drain()
	got := f.chunks("C1")
	a, b := got["timeline/"+ts(1)+"/0"], got["timeline/"+ts(2)+"/0"]
	assert.NotEqual(t, a.ID, b.ID)
	assert.Equal(t, a.Hash, b.Hash, "same text, one hash, two chunks")
	assert.Equal(t, a.Members, b.Members)
}

func TestPlanFoldsAPageIntoOnePassPerContainer(t *testing.T) {
	f := newFixture(t)
	f.drain()
	msgs := make([]store.Message, 0, 999)
	for i := 1; i <= 999; i++ {
		msgs = append(msgs, post("C1", ts(i), "U1", "message"))
	}
	f.add(msgs...)
	changes, err := f.st.PendingChanges(t.Context(), drainBatch)
	require.NoError(t, err)
	require.Len(t, changes, 999)
	work := plan(store.Collapse(changes))
	require.Len(t, work, 1)
	assert.Len(t, work[0].ts, 999)
	f.drain()
	f.requireCovered()
	f.requireMatchesRebuild("C1")
}

func TestFailedWriteReplaysOnceWithTheSameResult(t *testing.T) {
	ref := newFixture(t)
	f := newFixture(t)
	for _, x := range []*fixture{ref, f} {
		x.drain()
		x.add(post("C1", ts(1), "U1", "alpha beta"), post("C1", ts(2), "U2", "gamma"),
			reply("C1", ts(2), ts(3), "U1", "delta"))
	}
	ref.drain()
	queued := f.count("SELECT COUNT(*) FROM pending_changes")

	fail := errors.New("power cut")
	f.ix.beforeCommit = func() error { return fail }
	require.ErrorIs(t, f.ix.Drain(t.Context()), fail)
	assert.Zero(t, f.count("SELECT COUNT(*) FROM chunks"), "nothing committed")
	assert.Zero(t, f.count("SELECT COUNT(*) FROM embed_backlog"))
	assert.Equal(t, queued, f.count("SELECT COUNT(*) FROM pending_changes"), "changes still queued")

	f.ix.beforeCommit = nil
	f.drain()
	assert.Equal(t, ref.chunks("C1"), f.chunks("C1"))
	assert.Equal(t, ref.takeBacklog(), f.takeBacklog(), "each chunk queued once")
}

func TestReplayedChangeIsANoOp(t *testing.T) {
	f := newFixture(t)
	f.add(post("C1", ts(1), "U1", "alpha"), post("C1", ts(2), "U2", "beta"))
	f.drain()
	before := f.chunks("C1")
	f.takeBacklog()
	require.NoError(t, f.st.Write(t.Context(), func(tx *store.Tx) error {
		_, err := tx.SQL().ExecContext(tx.Context(), `INSERT INTO pending_changes (team_id, conversation_id, ts, op,
			enqueued_at) VALUES (?, 'C1', ?, 'edit', 0)`, team, ts(1))
		return err
	}))
	f.drain()
	assert.Equal(t, before, f.chunks("C1"))
	assert.Empty(t, f.takeBacklog())
}

func TestPurgedChangesRollBackThePass(t *testing.T) {
	f := newFixture(t)
	f.add(post("C1", ts(1), "U1", "alpha"))
	f.ix.beforeCommit = func() error {
		_, err := f.st.Reader().ExecContext(t.Context(), "SELECT 1") // keep the hook side-effect free
		return err
	}
	changes, err := f.st.PendingChanges(t.Context(), drainBatch)
	require.NoError(t, err)
	w := plan(store.Collapse(changes))[0]
	w.ids = append(w.ids, 999_999) // a row a purge already removed
	require.ErrorIs(t, f.ix.apply(t.Context(), names{}, w), store.ErrChangesGone)
	assert.Zero(t, f.count("SELECT COUNT(*) FROM chunks"))
}

func TestVersionMismatchRebuildsThroughTheQueue(t *testing.T) {
	f := newFixture(t)
	f.add(post("C1", ts(1), "U1", "alpha"), post("D1", ts(2), "U2", "beta"))
	f.drain()
	want := f.chunks("C1")
	assert.Equal(t, 1, f.count("SELECT COUNT(*) FROM chunker_versions WHERE version = ?", chunker.Version))
	require.NoError(t, f.ix.CheckVersions(t.Context()))
	assert.Equal(t, 2, f.count("SELECT COUNT(*) FROM chunks"), "a current version changes nothing")

	require.NoError(t, f.st.Write(t.Context(), func(tx *store.Tx) error {
		_, err := tx.SQL().ExecContext(tx.Context(), "UPDATE chunker_versions SET version = 0")
		return err
	}))
	f.takeBacklog()
	require.NoError(t, f.ix.CheckVersions(t.Context()))
	assert.Zero(t, f.count("SELECT COUNT(*) FROM chunks"))
	assert.Equal(t, 3, f.count("SELECT COUNT(*) FROM pending_changes WHERE op = 'rebuild'"), "one per conversation")
	pending, err := Pending(t.Context(), f.st.Reader(), team)
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{"C1": true, "C2": true, "D1": true}, pending)
	assert.Equal(t, chunker.Version, f.count("SELECT version FROM chunker_versions WHERE team_id = ?", team))

	f.drain()
	pending, err = Pending(t.Context(), f.st.Reader(), team)
	require.NoError(t, err)
	assert.Empty(t, pending)
	got := f.chunks("C1")
	require.Len(t, got, 1)
	assert.Equal(t, want["timeline/"+ts(1)+"/0"].Hash, got["timeline/"+ts(1)+"/0"].Hash)
	assert.Equal(t, []backlogRow{{Op: "reset"}}, f.takeBacklog(), "one reset stands for the whole rebuild")
}

func TestUnchunkedArchiveIsBuiltOnFirstCheck(t *testing.T) {
	f := newFixture(t)
	f.add(post("C1", ts(1), "U1", "alpha"))
	require.NoError(t, f.st.Write(t.Context(), func(tx *store.Tx) error {
		_, err := tx.SQL().ExecContext(tx.Context(), "DELETE FROM pending_changes")
		return err
	}))
	require.NoError(t, f.ix.CheckVersions(t.Context()))
	f.drain()
	f.requireCovered()
}

func TestTierMovesBetweenFullTextTables(t *testing.T) {
	f := newFixture(t)
	f.add(post("C2", ts(1), "U1", "zebra crossing"))
	f.drain()
	f.takeBacklog()
	match := func(table string) int {
		return f.count("SELECT COUNT(*) FROM " + table + " WHERE " + table + " MATCH 'zebra'")
	}
	assert.Equal(t, 1, match("chunks_fts_unjoined"))
	assert.Zero(t, match("chunks_fts_joined"))

	setJoined := func(joined bool) {
		f.write(func(tx *store.TeamTx) error {
			_, err := tx.SetMembership("C2", joined)
			return err
		})
		f.drain()
	}
	setJoined(true)
	assert.Equal(t, 1, match("chunks_fts_joined"))
	assert.Zero(t, match("chunks_fts_unjoined"))
	c := f.chunks("C2")["timeline/"+ts(1)+"/0"]
	assert.Equal(t, "joined", c.Tier)
	assert.Equal(t, []backlogRow{{ChunkID: c.ID, Hash: c.Hash, Op: "add"}}, f.takeBacklog(), "the vector copy follows the tier")

	setJoined(false)
	assert.Equal(t, 1, match("chunks_fts_unjoined"))
	assert.Zero(t, match("chunks_fts_joined"))
	f.requireCovered()
}
