//go:build integration

package content_test

import (
	"testing"
	"time"

	"github.com/AndreiD108/slack-cli/internal/fakeslack"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/stretchr/testify/require"
)

func TestInboxLifecycleThroughDaemon(t *testing.T) {
	ws := fakeslack.NewWorkspace("T0INBOX", "U0SELF")
	ws.AddConversation(fakeslack.SimConversation{ID: "C1", Name: "general", Kind: "channel", Member: true, Created: time.Now().Add(-time.Hour).Unix()})
	srv := fakeslack.New(fakeXOXC, fakeXOXD)
	t.Cleanup(srv.Close)
	srv.ServeWorkspace(ws)
	srv.ServeWrites(ws)
	srv.ServeSocket()
	e := newEnv(t)
	startDaemon(t, e, srv.URL)
	e.put("sim", "T0INBOX", "U0SELF", fakeXOXC, fakeXOXD)
	require.Zero(t, e.run("sync", "enable").code)
	require.Eventually(t, func() bool { return e.run("conversations", "get", "C1").code == 0 }, 5*time.Second, 10*time.Millisecond)
	require.Zero(t, e.run("sync", "disable").code)
	var a, b wire.InboxReply
	e.run("inbox", "create", "alpha").decode(t, &a)
	e.run("inbox", "create", "beta", "--cursor", a.Inbox.Cursor).decode(t, &b)
	require.Zero(t, a.Inbox.PendingCount)
	require.Nil(t, a.Inbox.LastCollectedAt)
	require.Nil(t, a.Inbox.LastAcknowledgedAt)
	var sent wire.MessageWritten
	e.run("messages", "send", "C1", "--text", "synthetic inbox message", "--consent-code", "code-sim").decode(t, &sent)
	require.Zero(t, e.run("messages", "edit", "C1", sent.TS, "--text", "synthetic edit", "--consent-code", "code-sim").code)
	var got wire.InboxReply
	e.run("inbox", "get", "alpha").decode(t, &got)
	require.Equal(t, int64(2), got.Inbox.PendingCount)
	e.run("inbox", "update", "alpha", "--event-type", "message_edited").decode(t, &got)
	require.Equal(t, int64(1), got.Inbox.PendingCount)
	require.Equal(t, a.Inbox.Cursor, got.Inbox.Cursor)
	require.Equal(t, a.Inbox.Generation, got.Inbox.Generation)
	var listed wire.InboxesReply
	e.run("inbox", "list").decode(t, &listed)
	require.Len(t, listed.Items, 2)
	e.run("inbox", "reset", "alpha").decode(t, &got)
	require.Zero(t, got.Inbox.PendingCount)
	require.NotEqual(t, a.Inbox.Generation, got.Inbox.Generation)
	e.run("inbox", "reset", "alpha", "--since", "2000-01-01").decode(t, &got)
	require.Equal(t, "clamped_to_recording_start", got.Inbox.Start.Adjustment)
	require.Equal(t, time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC), *got.Inbox.Start.RequestedAt)
	require.Equal(t, int64(1), got.Inbox.PendingCount)
	require.Equal(t, 2, e.run("inbox", "reset", "alpha", "--cursor", "invalid").code)
	require.Equal(t, 6, e.run("inbox", "create", "alpha").code)
	require.Zero(t, e.run("inbox", "delete", "alpha").code)
	require.Equal(t, 5, e.run("inbox", "get", "alpha").code)
	e.run("inbox", "get", "beta").decode(t, &got)
	require.Equal(t, int64(2), got.Inbox.PendingCount)
	require.Zero(t, e.run("messages", "get", "C1", sent.TS).code)
	var batch, repeated wire.InboxBatch
	e.run("inbox", "read", "beta", "--limit", "1").decode(t, &batch)
	require.Len(t, batch.Items, 1)
	require.Equal(t, "message_created", batch.Items[0].EventType)
	require.Equal(t, "synthetic edit", batch.Items[0].Message.Text)
	require.NotEmpty(t, batch.AckCursor)
	require.Len(t, batch.Freshness, 1)
	require.Equal(t, wire.ReasonSyncDisabled, batch.Freshness[0].Reason)
	require.Zero(t, e.run("messages", "delete", "C1", sent.TS, "--consent-code", "code-sim").code)
	e.run("inbox", "read", "beta", "--limit", "100").decode(t, &repeated)
	require.Equal(t, batch.BatchID, repeated.BatchID)
	require.Equal(t, batch.AckCursor, repeated.AckCursor)
	require.Equal(t, batch.Items[0].EventID, repeated.Items[0].EventID)
	require.True(t, repeated.Items[0].Message.Deleted)
	var ack wire.InboxAcknowledged
	e.run("inbox", "ack", "beta", "--cursor", batch.AckCursor).decode(t, &ack)
	require.True(t, ack.Acknowledged)
	e.run("inbox", "read", "beta").decode(t, &repeated)
	require.Len(t, repeated.Items, 2)
	require.Equal(t, "message_edited", repeated.Items[0].EventType)
	require.Equal(t, "message_deleted", repeated.Items[1].EventType)
	require.Zero(t, e.run("inbox", "ack", "beta", "--cursor", batch.AckCursor).code)
	var stillPending wire.InboxBatch
	e.run("inbox", "read", "beta").decode(t, &stillPending)
	require.Equal(t, repeated, stillPending)
	e.put("other", "T0OTHER", "U0OTHER", fakeXOXC, fakeXOXD)
	require.Zero(t, e.run("--login", "other", "sync", "disable").code)
	e.run("--login", "other", "inbox", "list").decode(t, &listed)
	require.Empty(t, listed.Items)
	require.Equal(t, 2, e.run("--login", "other", "inbox", "create", "foreign", "--cursor", b.Inbox.Cursor).code)
	require.Zero(t, e.run("--login", "other", "inbox", "create", "beta").code)
	var empty wire.InboxBatch
	e.run("--login", "other", "inbox", "read", "beta").decode(t, &empty)
	require.Empty(t, empty.Items)
	require.Len(t, empty.Freshness, 1, "an empty read still reports sync off")
	require.Equal(t, wire.ReasonSyncDisabled, empty.Freshness[0].Reason)
	require.Equal(t, 6, e.run("--login", "other", "inbox", "ack", "beta", "--cursor", batch.AckCursor).code)
	e.run("--login", "sim", "inbox", "get", "beta").decode(t, &got)
	require.Equal(t, int64(2), got.Inbox.PendingCount)
}
