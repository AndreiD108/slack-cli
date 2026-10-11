package inbox_test

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/inbox"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/store"
	"github.com/stretchr/testify/require"
)

func (f *fixture) collect(t *testing.T, name string, limit int) *inbox.Batch {
	t.Helper()
	b, err := f.s.Collect(t.Context(), f.scope, "U1", name, limit)
	require.NoError(t, err)
	return b
}

func (f *fixture) ack(t *testing.T, name, cursor string) wire.InboxAcknowledged {
	t.Helper()
	r, err := f.s.Acknowledge(t.Context(), f.scope, "U1", name, cursor)
	require.NoError(t, err)
	require.True(t, r.Acknowledged)
	return r
}

func (f *fixture) restart(t *testing.T) {
	t.Helper()
	require.NoError(t, f.s.Store.Close())
	f.open(t)
}

func (f *fixture) mode(t *testing.T, name, mode string) {
	t.Helper()
	require.NoError(t, f.s.Store.WriteTeam(t.Context(), f.scope, func(tx *store.TeamTx) error {
		b, err := tx.Journal("U1")
		if err != nil {
			return err
		}
		rows, err := inbox.Inboxes(tx, b.Head.JournalIdentity, name)
		if err != nil {
			return err
		}
		return inbox.SetDeliveryMode(tx, rows[0], mode)
	}))
}

func TestBatchRestartRepeatAndSingleCursor(t *testing.T) {
	f := setup(t)
	initial := f.manage(t, "create", wire.InboxRequest{Name: "a"}).(wire.InboxReply).Inbox
	f.manage(t, "create", wire.InboxRequest{Name: "b"})
	require.Nil(t, f.collect(t, "a", 100))
	for i := range 103 {
		f.write(t, fmt.Sprintf("edit %d", i))
	}
	f.restart(t)
	batch := f.collect(t, "a", 100)
	require.Len(t, batch.Entries, 100)
	require.Equal(t, initial.Cursor, f.get(t, "a").Cursor)
	require.NotNil(t, f.get(t, "a").LastCollectedAt)
	require.Nil(t, f.get(t, "a").LastAcknowledgedAt)
	// Processing only three useful items still acknowledges the whole examined range.
	useful := []store.JournalEntry{batch.Entries[0], batch.Entries[49], batch.Entries[99]}
	require.Len(t, useful, 3)
	f.restart(t)
	require.Equal(t, batch, f.collect(t, "a", 1))
	f.now = f.now.Add(time.Second)
	ack := f.ack(t, "a", batch.AckCursor)
	require.Equal(t, inbox.Cursor(batch.End), ack.Cursor)
	require.Equal(t, int64(3), f.get(t, "a").PendingCount)
	require.Equal(t, int64(103), f.get(t, "b").PendingCount)
	f.restart(t)
	require.Equal(t, ack, f.ack(t, "a", batch.AckCursor))
	next := f.collect(t, "a", 100)
	require.Len(t, next.Entries, 3)
	require.Greater(t, next.Entries[0].Sequence, batch.End.Sequence)
	f.ack(t, "a", batch.AckCursor)
	require.Equal(t, next, f.collect(t, "a", 1))
	f.ack(t, "a", next.AckCursor)
	require.Nil(t, f.collect(t, "a", 100))
	entries, err := f.s.Store.JournalEntries(t.Context(), batch.Start, 1000)
	require.NoError(t, err)
	require.Len(t, entries, 103)
}

func TestBatchFiltersAndZeroMatchProgress(t *testing.T) {
	f := setup(t)
	f.manage(t, "create", wire.InboxRequest{Name: "a", EventTypes: []string{"message_edited"}})
	f.write(t, "created")
	zero := f.collect(t, "a", 1)
	require.NotNil(t, zero)
	require.Empty(t, zero.Entries)
	require.NotEmpty(t, zero.AckCursor)
	f.write(t, "first edit")
	require.Equal(t, zero, f.collect(t, "a", 100))
	f.ack(t, "a", zero.AckCursor)
	first := f.collect(t, "a", 1)
	require.Len(t, first.Entries, 1)
	require.Equal(t, store.MessageEdited, first.Entries[0].Kind)
	f.manage(t, "update", wire.InboxRequest{Name: "a", EventTypes: []string{"reaction_added"}})
	f.write(t, "excluded edit")
	require.NoError(t, f.s.Store.WriteTeam(t.Context(), f.scope, func(tx *store.TeamTx) error {
		_, err := tx.AddReaction("C1", "1700000000.000001", "eyes", "U2")
		return err
	}))
	require.Equal(t, int64(2), f.get(t, "a").PendingCount)
	require.Equal(t, first, f.collect(t, "a", 100))
	f.ack(t, "a", first.AckCursor)
	next := f.collect(t, "a", 1)
	require.Len(t, next.Entries, 1)
	require.Equal(t, store.ReactionAdded, next.Entries[0].Kind)
	require.Greater(t, next.SelectionRevision, first.SelectionRevision)
	f.ack(t, "a", next.AckCursor)
	require.Zero(t, f.get(t, "a").PendingCount)
	require.Nil(t, f.collect(t, "a", 1))
}

func TestBatchTokenFencesAndModeSwitch(t *testing.T) {
	f := setup(t)
	initial := f.manage(t, "create", wire.InboxRequest{Name: "a"}).(wire.InboxReply).Inbox
	f.manage(t, "create", wire.InboxRequest{Name: "b"})
	f.write(t, "one")
	b := f.collect(t, "a", 100)
	for _, q := range []struct{ name, token string }{{"b", b.AckCursor}, {"a", initial.Cursor}, {"a", "invalid"}} {
		_, err := f.s.Acknowledge(t.Context(), f.scope, "U1", q.name, q.token)
		require.Equal(t, failure.Conflict, failure.From(err).Class)
	}
	f.mode(t, "a", "webhook")
	_, err := f.s.Collect(t.Context(), f.scope, "U1", "a", 100)
	require.Equal(t, failure.Conflict, failure.From(err).Class)
	_, err = f.s.Acknowledge(t.Context(), f.scope, "U1", "a", b.AckCursor)
	require.Equal(t, failure.Conflict, failure.From(err).Class)
	f.manage(t, "list", wire.InboxRequest{})
	f.manage(t, "update", wire.InboxRequest{Name: "a", EventTypes: []string{"message_deleted"}})
	f.mode(t, "a", "manual")
	changed := f.collect(t, "a", 1)
	require.Equal(t, b.ID, changed.ID)
	require.Equal(t, b.Entries, changed.Entries)
	require.NotEqual(t, b.AckCursor, changed.AckCursor)
	_, err = f.s.Acknowledge(t.Context(), f.scope, "U1", "a", b.AckCursor)
	require.Equal(t, failure.Conflict, failure.From(err).Class)
	f.ack(t, "a", changed.AckCursor)
	f.mode(t, "a", "webhook")
	_, err = f.s.Acknowledge(t.Context(), f.scope, "U1", "a", changed.AckCursor)
	require.Equal(t, failure.Conflict, failure.From(err).Class)
	f.mode(t, "a", "manual")
	_, err = f.s.Acknowledge(t.Context(), f.scope, "U1", "a", changed.AckCursor)
	require.Equal(t, failure.Conflict, failure.From(err).Class)
	f.manage(t, "reset", wire.InboxRequest{Name: "a", Cursor: initial.Cursor})
	_, err = f.s.Acknowledge(t.Context(), f.scope, "U1", "a", changed.AckCursor)
	require.Equal(t, failure.Conflict, failure.From(err).Class)
	f.mode(t, "a", "webhook")
	f.manage(t, "delete", wire.InboxRequest{Name: "a"})
	f.manage(t, "create", wire.InboxRequest{Name: "a", Cursor: initial.Cursor})
	_, err = f.s.Acknowledge(t.Context(), f.scope, "U1", "a", b.AckCursor)
	require.Equal(t, failure.Conflict, failure.From(err).Class)
	old := f.collect(t, "a", 100)
	_, err = f.s.Store.Purge(t.Context(), "T1")
	require.NoError(t, err)
	f.bind(t, "T1", "U1", 1)
	f.manage(t, "create", wire.InboxRequest{Name: "a"})
	_, err = f.s.Acknowledge(t.Context(), f.scope, "U1", "a", old.AckCursor)
	require.Equal(t, failure.Conflict, failure.From(err).Class)
}

func TestConcurrentCollectorsAndResetAckRace(t *testing.T) {
	f := setup(t)
	initial := f.manage(t, "create", wire.InboxRequest{Name: "a"}).(wire.InboxReply).Inbox
	f.write(t, "one")
	const n = 8
	var wg sync.WaitGroup
	batches := make([]*inbox.Batch, n)
	errs := make([]error, n)
	start := make(chan struct{})
	for i := range n {
		wg.Go(func() { <-start; batches[i], errs[i] = f.s.Collect(t.Context(), f.scope, "U1", "a", i+1) })
	}
	close(start)
	wg.Wait()
	for i := range n {
		require.NoError(t, errs[i])
		require.Equal(t, batches[0], batches[i])
	}
	b := batches[0]
	start = make(chan struct{})
	var resetErr, ackErr error
	wg.Go(func() {
		<-start
		_, resetErr = f.s.Manage(t.Context(), f.scope, "U1", "reset", wire.InboxRequest{Name: "a", Cursor: initial.Cursor})
	})
	wg.Go(func() { <-start; _, ackErr = f.s.Acknowledge(t.Context(), f.scope, "U1", "a", b.AckCursor) })
	close(start)
	wg.Wait()
	require.NoError(t, resetErr)
	if ackErr != nil {
		require.Equal(t, failure.Conflict, failure.From(ackErr).Class)
	}
	require.Equal(t, initial.Cursor, f.get(t, "a").Cursor)
	require.Equal(t, int64(1), f.get(t, "a").PendingCount)
	_, err := f.s.Acknowledge(t.Context(), f.scope, "U1", "a", b.AckCursor)
	require.Equal(t, failure.Conflict, failure.From(err).Class)
}
