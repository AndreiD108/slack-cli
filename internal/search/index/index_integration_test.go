//go:build integration

package index

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/store"
)

// TestRunFollowsMessagesAcrossJoinAndLeave runs the indexer as the daemon
// does, woken by store commits, through edits, replies, deletes, a join, and
// a leave.
func TestRunFollowsMessagesAcrossJoinAndLeave(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.ix.Run(ctx)
	}()
	t.Cleanup(func() { cancel(); <-done })

	settled := func() {
		t.Helper()
		require.Eventually(t, func() bool { return f.count("SELECT COUNT(*) FROM pending_changes") == 0 },
			10*time.Second, 10*time.Millisecond, "index never drained")
		f.requireCovered()
	}
	found := func(tier store.Tier, term string) []string {
		t.Helper()
		got, err := Lexical(t.Context(), f.st.Reader(), LexicalQuery{TeamID: team, Tier: tier, Terms: []string{term}, Limit: 10})
		require.NoError(t, err)
		var convs []string
		for _, c := range got {
			var conv string
			require.NoError(t, f.st.Reader().QueryRowContext(t.Context(), "SELECT conversation_id FROM chunks WHERE id = ?",
				c.ChunkID).Scan(&conv))
			convs = append(convs, conv)
		}
		return convs
	}
	setJoined := func(joined bool) {
		f.write(func(tx *store.TeamTx) error {
			_, err := tx.SetMembership("C2", joined)
			return err
		})
		settled()
	}

	f.add(
		post("C1", ts(1), "U1", "general zebra news"),
		post("C2", ts(2), "U2", "random zebra sighting"),
		reply("C2", ts(2), ts(3), "U1", "an okapi in the replies"),
		post("C2", ts(4), "U1", words(500)+" tapir"),
	)
	settled()
	assert.Equal(t, []string{"C2"}, found(store.TierUnjoined, "zebra"))
	assert.Equal(t, []string{"C1"}, found(store.TierJoined, "zebra"))
	assert.Equal(t, []string{"C2"}, found(store.TierUnjoined, "tapir"), "an oversized message is split, still found")

	setJoined(true)
	assert.Empty(t, found(store.TierUnjoined, "zebra"))
	assert.ElementsMatch(t, []string{"C1", "C2"}, found(store.TierJoined, "zebra"))
	assert.Equal(t, []string{"C2"}, found(store.TierJoined, "okapi"))

	f.write(func(tx *store.TeamTx) error {
		m := reply("C2", ts(2), ts(3), "U1", "a quokka in the replies")
		m.EditedTS = ts(9)
		if _, err := tx.UpsertMessage(m); err != nil {
			return err
		}
		_, err := tx.DeleteMessage("C1", ts(1), "")
		return err
	})
	settled()
	assert.Empty(t, found(store.TierJoined, "okapi"), "the edit replaced the old text")
	assert.Equal(t, []string{"C2"}, found(store.TierJoined, "quokka"))
	assert.Equal(t, []string{"C2"}, found(store.TierJoined, "zebra"), "the deleted message is gone")

	setJoined(false)
	assert.Empty(t, found(store.TierJoined, "quokka"))
	assert.Equal(t, []string{"C2"}, found(store.TierUnjoined, "quokka"))
	assert.Equal(t, []string{"C2"}, found(store.TierUnjoined, "tapir"))
	f.requireMatchesRebuild("C2")
}
