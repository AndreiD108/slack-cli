package index

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/store"
)

func TestUserChangesRerenderTheChunksNamingThem(t *testing.T) {
	f := newFixture(t)
	f.add(
		post("C1", ts(1), "U3", "an early note"),
		post("C1", ts(2), "U1", "plain words "+words(120)),
		post("C2", ts(3), "U1", "thread opener"),
		reply("C2", ts(3), ts(4), "U2", "ask <@U3> about it"),
		post("D1", ts(5), "U2", "unrelated"),
	)
	f.drain()
	f.takeBacklog()
	before := map[string]map[string]chunkRow{}
	for _, conv := range []string{"C1", "C2", "D1"} {
		before[conv] = f.chunks(conv)
	}
	early := before["C1"]["timeline/"+ts(1)+"/0"]
	assert.Contains(t, early.Text, "@U3: an early note", "an unknown author renders as its id")
	match := func(term string) int {
		return f.count("SELECT COUNT(*) FROM chunks_fts_joined WHERE chunks_fts_joined MATCH ?", term) +
			f.count("SELECT COUNT(*) FROM chunks_fts_unjoined WHERE chunks_fts_unjoined MATCH ?", term)
	}
	require.Zero(t, match("carol"))

	f.write(func(tx *store.TeamTx) error { return tx.UpsertUser(store.User{ID: "U3", Name: "carol"}) })
	f.drain()
	f.requireCovered()
	after := f.chunks("C1")
	assert.Contains(t, after["timeline/"+ts(1)+"/0"].Text, "@carol: an early note")
	thread := f.chunks("C2")["thread/"+ts(3)+"/0"]
	assert.Contains(t, thread.Text, "ask @carol about it")
	assert.Equal(t, 2, match("carol"), "the full-text tables follow")

	var changed []backlogRow
	for _, conv := range []string{"C1", "C2", "D1"} {
		for k, c := range f.chunks(conv) {
			b := before[conv][k]
			assert.Equal(t, b.ID, c.ID, k)
			assert.Equal(t, b.Members, c.Members, "%s: message revisions are untouched", k)
			if b.Hash != c.Hash {
				changed = append(changed, backlogRow{ChunkID: c.ID, Hash: c.Hash, Op: "add"})
			}
		}
		f.requireMatchesRebuild(conv)
	}
	assert.NotEmpty(t, changed)
	assert.ElementsMatch(t, changed, f.takeBacklog(), "exactly the re-rendered chunks are re-embedded")
	assert.Equal(t, before["D1"], f.chunks("D1"))

	f.write(func(tx *store.TeamTx) error {
		return tx.UpsertUser(store.User{ID: "U9", Name: "nobody"})
	})
	f.drain()
	assert.Empty(t, f.takeBacklog(), "a user no chunk names changes nothing")
}

func TestQueuedUserChangeMarksTheConversationsNamingThem(t *testing.T) {
	f := newFixture(t)
	f.add(post("C1", ts(1), "U3", "note"), reply("C2", ts(2), ts(3), "U1", "ask <@U3>"), post("D1", ts(4), "U2", "x"))
	f.drain()
	f.write(func(tx *store.TeamTx) error { return tx.UpsertUser(store.User{ID: "U3", Name: "carol"}) })
	pending, err := Pending(t.Context(), f.st.Reader(), team)
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{"C1": true, "C2": true}, pending)
	f.drain()
	pending, err = Pending(t.Context(), f.st.Reader(), team)
	require.NoError(t, err)
	assert.Empty(t, pending)
}

func TestPurgeFencesEveryPassOfAUserChange(t *testing.T) {
	f := newFixture(t)
	f.add(post("C1", ts(1), "U3", "note"), post("C2", ts(2), "U3", "other"))
	f.drain()
	before := map[string]map[string]chunkRow{"C1": f.chunks("C1"), "C2": f.chunks("C2")}
	f.write(func(tx *store.TeamTx) error { return tx.UpsertUser(store.User{ID: "U3", Name: "carol"}) })
	changes, err := f.st.PendingChanges(t.Context(), drainBatch)
	require.NoError(t, err)
	works, err := f.ix.userWork(t.Context(), plan(store.Collapse(changes))[0])
	require.NoError(t, err)
	require.Len(t, works, 2)
	assert.Empty(t, works[0].ids, "only the last pass acks")
	assert.NotEmpty(t, works[0].fence)

	require.NoError(t, f.st.Write(t.Context(), func(tx *store.Tx) error {
		_, err := tx.SQL().ExecContext(tx.Context(), "DELETE FROM pending_changes") // a purge
		return err
	}))
	for _, w := range works {
		require.ErrorIs(t, f.ix.apply(t.Context(), names{}, w), store.ErrChangesGone)
	}
	for conv, want := range before {
		assert.Equal(t, want, f.chunks(conv), "%s: nothing written after the purge", conv)
	}
}
