package inbox_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/inbox"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/store"
	"github.com/stretchr/testify/require"
)

type fixture struct {
	s     *inbox.Service
	scope store.Scope
	now   time.Time
	dir   string
}

func setup(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{scope: store.Scope{TeamID: "T1", Generation: 1}, now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), dir: t.TempDir()}
	f.open(t)
	t.Cleanup(func() { require.NoError(t, f.s.Store.Close()) })
	f.bind(t, "T1", "U1", 1)
	return f
}

func (f *fixture) open(t *testing.T) {
	t.Helper()
	s, err := store.Open(t.Context(), store.Options{Dir: f.dir, Now: func() time.Time { return f.now }})
	require.NoError(t, err)
	f.s = &inbox.Service{Store: s}
}

func (f *fixture) bind(t *testing.T, team, user string, gen uint64) {
	t.Helper()
	require.NoError(t, f.s.Store.Bind(t.Context(), store.Binding{TeamID: team, UserID: user, Login: "login-" + team, Host: "synthetic.slack.com", Generation: gen}))
}

func (f *fixture) manage(t *testing.T, op string, q wire.InboxRequest) any {
	t.Helper()
	r, err := f.s.Manage(t.Context(), f.scope, "U1", op, q)
	require.NoError(t, err)
	return r
}

func (f *fixture) get(t *testing.T, name string) wire.Inbox {
	t.Helper()
	return f.manage(t, "get", wire.InboxRequest{Name: name}).(wire.InboxReply).Inbox
}

func (f *fixture) write(t *testing.T, text string) {
	t.Helper()
	require.NoError(t, f.s.Store.WriteTeam(t.Context(), f.scope, func(tx *store.TeamTx) error {
		if err := tx.UpsertConversation(store.Conversation{ID: "C1", Kind: store.KindChannel}); err != nil {
			return err
		}
		_, err := tx.UpsertMessage(store.Message{Conversation: "C1", TS: "1700000000.000001", User: "U1", Text: text})
		return err
	}))
}

func (f *fixture) fail(t *testing.T, class failure.Class, op string, q wire.InboxRequest) {
	t.Helper()
	_, err := f.s.Manage(t.Context(), f.scope, "U1", op, q)
	require.Error(t, err)
	require.Equal(t, class, failure.From(err).Class)
}

func TestIndependentStartsSelectionAndDeletion(t *testing.T) {
	f := setup(t)
	f.write(t, "before")
	a := f.manage(t, "create", wire.InboxRequest{Name: "a"}).(wire.InboxReply).Inbox
	require.Len(t, a.EventTypes, 5)
	require.Zero(t, a.PendingCount)
	require.Nil(t, a.LastCollectedAt)
	require.Nil(t, a.LastAcknowledgedAt)
	require.Equal(t, "manual", a.DeliveryMode)
	require.Equal(t, "idle", a.DeliveryState)
	f.fail(t, failure.Conflict, "create", wire.InboxRequest{Name: "a"})
	b := f.manage(t, "create", wire.InboxRequest{Name: "b", Since: "2025-12-01T00:00:00Z"}).(wire.InboxReply).Inbox
	require.Equal(t, int64(1), b.PendingCount)
	require.Equal(t, "clamped_to_recording_start", b.Start.Adjustment)
	require.Equal(t, f.now, *b.Start.EffectiveAt)
	require.Equal(t, time.Date(2025, 12, 1, 0, 0, 0, 0, time.UTC), *b.Start.RequestedAt)
	f.now = f.now.Add(time.Second)
	f.write(t, "edit one")
	f.write(t, "edit two")
	require.NoError(t, f.s.Store.WriteTeam(t.Context(), f.scope, func(tx *store.TeamTx) error {
		_, err := tx.AddReaction("C1", "1700000000.000001", "eyes", "U2")
		return err
	}))
	require.Equal(t, int64(3), f.get(t, "a").PendingCount)
	require.Equal(t, int64(4), f.get(t, "b").PendingCount)
	changed := f.manage(t, "update", wire.InboxRequest{Name: "a", EventTypes: []string{"message_edited", "message_edited"}}).(wire.InboxReply).Inbox
	require.Equal(t, int64(2), changed.PendingCount)
	require.Equal(t, a.Cursor, changed.Cursor)
	require.Equal(t, a.Generation, changed.Generation)
	require.Equal(t, []string{"message_edited"}, changed.EventTypes)
	f.manage(t, "delete", wire.InboxRequest{Name: "a"})
	f.fail(t, failure.NotFound, "get", wire.InboxRequest{Name: "a"})
	require.Equal(t, int64(4), f.get(t, "b").PendingCount)
	require.Len(t, f.manage(t, "list", wire.InboxRequest{}).(wire.InboxesReply).Items, 1)
	msg, err := f.s.Store.Message(t.Context(), "T1", "C1", "1700000000.000001")
	require.NoError(t, err)
	require.Equal(t, "edit two", msg.Text)
}

func TestTimeTiesAndEmptyHistory(t *testing.T) {
	f := setup(t)
	empty := f.manage(t, "create", wire.InboxRequest{Name: "empty", Since: "2020-01-01T00:00:00Z"}).(wire.InboxReply).Inbox
	require.Zero(t, empty.PendingCount)
	require.NotEmpty(t, empty.Start.Cursor)
	f.now = f.now.Add(time.Second)
	f.write(t, "first")
	f.write(t, "second")
	at := f.now.Format(time.RFC3339Nano)
	tied := f.manage(t, "create", wire.InboxRequest{Name: "tied", Since: at}).(wire.InboxReply).Inbox
	require.Equal(t, int64(2), tied.PendingCount)
	require.Empty(t, tied.Start.Adjustment)
	after := f.manage(t, "create", wire.InboxRequest{Name: "after", Since: f.now.Add(time.Microsecond).Format(time.RFC3339Nano)}).(wire.InboxReply).Inbox
	require.Zero(t, after.PendingCount)
	replay := f.manage(t, "create", wire.InboxRequest{Name: "replay", Cursor: empty.Cursor}).(wire.InboxReply).Inbox
	require.Equal(t, int64(2), replay.PendingCount)
}

func TestResetFencesAndRestart(t *testing.T) {
	f := setup(t)
	old := f.manage(t, "create", wire.InboxRequest{Name: "a"}).(wire.InboxReply).Inbox
	var captured inbox.Inbox
	require.NoError(t, f.s.Store.WriteTeam(t.Context(), f.scope, func(tx *store.TeamTx) error {
		b, err := tx.Journal("U1")
		if err != nil {
			return err
		}
		rows, err := inbox.Inboxes(tx, b.Head.JournalIdentity, "a")
		if err == nil {
			captured = rows[0]
		}
		return err
	}))
	f.write(t, "later")
	reset := f.manage(t, "reset", wire.InboxRequest{Name: "a"}).(wire.InboxReply).Inbox
	require.NotEqual(t, old.Generation, reset.Generation)
	require.Zero(t, reset.PendingCount)
	require.NoError(t, f.s.Store.Close())
	f.open(t)
	require.Equal(t, reset, f.get(t, "a"))
	require.ErrorIs(t, f.s.Store.WriteTeam(t.Context(), f.scope, func(tx *store.TeamTx) error { return inbox.ConfigureInbox(tx, captured) }), inbox.ErrInboxNotFound)
	require.ErrorIs(t, f.s.Store.WriteTeam(t.Context(), f.scope, func(tx *store.TeamTx) error { return inbox.DeleteInbox(tx, captured) }), inbox.ErrInboxNotFound)
	replay := f.manage(t, "reset", wire.InboxRequest{Name: "a", Cursor: old.Cursor}).(wire.InboxReply).Inbox
	require.Equal(t, int64(1), replay.PendingCount)
	f.manage(t, "delete", wire.InboxRequest{Name: "a"})
	recreated := f.manage(t, "create", wire.InboxRequest{Name: "a"}).(wire.InboxReply).Inbox
	require.NotEqual(t, replay.Generation, recreated.Generation)
	require.NoError(t, f.s.Store.Bind(t.Context(), store.Binding{TeamID: "T1", UserID: "U1", Login: "renamed", Host: "synthetic.slack.com", Generation: 2}))
	f.scope.Generation = 2
	require.Equal(t, recreated.Cursor, f.get(t, "a").Cursor)
}

func TestCursorIdentityAndPurge(t *testing.T) {
	f := setup(t)
	f.write(t, "one")
	original := f.manage(t, "create", wire.InboxRequest{Name: "a"}).(wire.InboxReply).Inbox
	f.bind(t, "T2", "U2", 1)
	otherScope := store.Scope{TeamID: "T2", Generation: 1}
	_, err := f.s.Manage(t.Context(), otherScope, "U2", "create", wire.InboxRequest{Name: "a", Cursor: original.Cursor})
	require.Equal(t, failure.Usage, failure.From(err).Class)
	_, err = f.s.Manage(t.Context(), otherScope, "U2", "create", wire.InboxRequest{Name: "a"})
	require.NoError(t, err)
	_, err = f.s.Manage(t.Context(), f.scope, "U2", "list", wire.InboxRequest{})
	require.Equal(t, failure.Conflict, failure.From(err).Class)
	bounds, err := f.s.Store.Journal(t.Context(), "T1", "U1")
	require.NoError(t, err)
	for _, change := range []func(*store.JournalPosition){func(p *store.JournalPosition) { p.Sequence = -1 }, func(p *store.JournalPosition) { p.Sequence++ }, func(p *store.JournalPosition) { p.ArchiveID = "other" }, func(p *store.JournalPosition) { p.Epoch = "old" }} {
		p := bounds.Head
		change(&p)
		f.fail(t, failure.Usage, "reset", wire.InboxRequest{Name: "a", Cursor: inbox.Cursor(p)})
	}
	f.fail(t, failure.Usage, "reset", wire.InboxRequest{Name: "a", Cursor: "not-a-cursor"})
	deleted, err := f.s.Store.Purge(t.Context(), "T1")
	require.NoError(t, err)
	require.Equal(t, int64(1), deleted["inboxes"])
	f.bind(t, "T1", "U1", 2)
	f.scope.Generation = 2
	require.Empty(t, f.manage(t, "list", wire.InboxRequest{}).(wire.InboxesReply).Items)
	f.fail(t, failure.Usage, "create", wire.InboxRequest{Name: "a", Cursor: original.Cursor})
	r, err := f.s.Manage(t.Context(), otherScope, "U2", "list", wire.InboxRequest{})
	require.NoError(t, err)
	require.Len(t, r.(wire.InboxesReply).Items, 1)
}

func TestAtomicRegistrationWithConcurrentWriter(t *testing.T) {
	f := setup(t)
	entered, release, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		done <- f.s.Store.WriteTeam(t.Context(), f.scope, func(tx *store.TeamTx) error {
			if err := tx.UpsertConversation(store.Conversation{ID: "C1", Kind: store.KindChannel}); err != nil {
				return err
			}
			if _, err := tx.UpsertMessage(store.Message{Conversation: "C1", TS: "1700000000.000001", Text: "before"}); err != nil {
				return err
			}
			close(entered)
			<-release
			return nil
		})
	}()
	<-entered
	created := make(chan error, 1)
	go func() {
		_, err := f.s.Manage(t.Context(), f.scope, "U1", "create", wire.InboxRequest{Name: "atomic"})
		created <- err
	}()
	close(release)
	require.NoError(t, <-done)
	require.NoError(t, <-created)
	require.Zero(t, f.get(t, "atomic").PendingCount)
	f.write(t, "after")
	require.Equal(t, int64(1), f.get(t, "atomic").PendingCount)
}

func TestInvalidManagementInputs(t *testing.T) {
	f := setup(t)
	for i, q := range []wire.InboxRequest{{Name: "bad name"}, {Name: "a", Since: "bad"}, {Name: "a", Since: "2026-01-01T00:00:00Z", Cursor: "x"}, {Name: "a", EventTypes: []string{}}, {Name: "a", EventTypes: []string{"wrong"}}} {
		t.Run(fmt.Sprint(i), func(t *testing.T) { f.fail(t, failure.Usage, "create", q) })
	}
	require.Empty(t, f.manage(t, "list", wire.InboxRequest{}).(wire.InboxesReply).Items)
}
