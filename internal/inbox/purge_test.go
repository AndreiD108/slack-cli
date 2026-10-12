package inbox_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/inbox"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/store"
)

const (
	purgedTS = "1700000000.000001"
	keptTS   = "1700000900.000001"
)

func (f *fixture) post(t *testing.T, ts string) {
	t.Helper()
	require.NoError(t, f.s.Store.WriteTeam(t.Context(), f.scope, func(tx *store.TeamTx) error {
		if err := tx.UpsertConversation(store.Conversation{ID: "C1", Kind: store.KindChannel}); err != nil {
			return err
		}
		_, err := tx.UpsertMessage(store.Message{Conversation: "C1", TS: ts, User: "U1", Text: "m"})
		return err
	}))
}

func TestAgePurgeInvalidatesOnlyBatchesThatLostAMember(t *testing.T) {
	f := setup(t)
	f.manage(t, "create", wire.InboxRequest{Name: "old"})
	f.post(t, purgedTS)
	f.manage(t, "create", wire.InboxRequest{Name: "new"})
	f.post(t, keptTS)

	old, untouched := f.collect(t, "old", 10), f.collect(t, "new", 10)
	require.Len(t, old.Entries, 2)
	require.Len(t, untouched.Entries, 1, "created after the purged message")

	var n int
	require.NoError(t, f.s.Store.WriteTeam(t.Context(), f.scope, func(tx *store.TeamTx) error {
		if _, err := tx.PurgeOlder(store.Cutoffs{Member: "1700000500.000000", Unjoined: "1700000500.000000"}); err != nil {
			return err
		}
		var err error
		n, err = inbox.InvalidatePurged(tx)
		return err
	}))
	assert.Equal(t, 1, n)

	assert.Equal(t, untouched.ID, f.collect(t, "new", 10).ID, "a batch with every member kept stays pending")
	rebuilt := f.collect(t, "old", 10)
	assert.NotEqual(t, old.ID, rebuilt.ID, "the next read builds a new batch")
	require.Len(t, rebuilt.Entries, 1)
	assert.Equal(t, keptTS, rebuilt.Entries[0].TS)
}
