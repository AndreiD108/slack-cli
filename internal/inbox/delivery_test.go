package inbox

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/reads"
	"github.com/AndreiD108/slack-cli/internal/store"
	"github.com/stretchr/testify/require"
)

type deliveryFixture struct {
	s     *Service
	scope store.Scope
	clock atomic.Int64
	dir   string
}

func newDeliveryFixture(t *testing.T) *deliveryFixture {
	t.Helper()
	f := &deliveryFixture{scope: store.Scope{TeamID: "T1", Generation: 1}, dir: t.TempDir()}
	f.clock.Store(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).UnixMilli())
	f.open(t)
	t.Cleanup(func() { require.NoError(t, f.s.Store.Close()) })
	require.NoError(t, f.s.Store.Bind(t.Context(), store.Binding{TeamID: "T1", UserID: "U1", Login: "synthetic", Host: "synthetic.slack.com", Generation: 1}))
	f.manage(t, "create", wire.InboxRequest{Name: "a"})
	return f
}
func (f *deliveryFixture) now() time.Time { return time.UnixMilli(f.clock.Load()).UTC() }
func (f *deliveryFixture) open(t *testing.T) {
	t.Helper()
	db, err := store.Open(t.Context(), store.Options{Dir: f.dir, Now: f.now})
	require.NoError(t, err)
	f.s = &Service{Store: db, Now: f.now, Random: func() float64 { return 1 }}
}

func (f *deliveryFixture) manage(t *testing.T, op string, q wire.InboxRequest) {
	t.Helper()
	_, err := f.s.Manage(t.Context(), f.scope, "U1", op, q)
	require.NoError(t, err)
}

func (f *deliveryFixture) configure(t *testing.T, op string, q wire.InboxWebhookRequest) {
	t.Helper()
	if q.Name == "" {
		q.Name = "a"
	}
	_, err := f.s.ConfigureWebhook(t.Context(), f.scope, "U1", op, q)
	require.NoError(t, err)
}

func (f *deliveryFixture) set(t *testing.T, url string, size, wait int) {
	t.Helper()
	f.configure(t, "set", wire.InboxWebhookRequest{URL: url, BatchSize: size, MaxWaitSeconds: wait})
}

func (f *deliveryFixture) state(t *testing.T) Inbox {
	t.Helper()
	var v Inbox
	require.NoError(t, f.s.withInbox(t.Context(), f.scope, "U1", "a", func(_ *store.TeamTx, row Inbox) error { v = row; return nil }))
	return v
}

func (f *deliveryFixture) write(t *testing.T, text string) {
	t.Helper()
	require.NoError(t, f.s.Store.WriteTeam(t.Context(), f.scope, func(tx *store.TeamTx) error {
		if err := tx.UpsertConversation(store.Conversation{ID: "C1", Kind: store.KindChannel}); err != nil {
			return err
		}
		_, err := tx.UpsertMessage(store.Message{Conversation: "C1", TS: "1700000000.000001", User: "U1", Text: text})
		return err
	}))
}

func (f *deliveryFixture) render(ctx context.Context, b *Batch) (wire.InboxBatch, error) {
	r := &reads.Reader{Store: f.s.Store}
	items, fresh, err := r.JournalEvents(ctx, reads.Scope{TeamID: "T1", UserID: "U1"}, b.Start.JournalIdentity, b.Entries)
	return wire.InboxBatch{Items: items, Freshness: fresh}, err
}

func (f *deliveryFixture) deliver(t *testing.T) {
	t.Helper()
	f.s.deliver(t.Context(), f.scope, "U1", "a", f.render)
}

func TestDeliveryThresholdAndFirstSelectedClock(t *testing.T) {
	f := newDeliveryFixture(t)
	f.set(t, "http://127.0.0.1:1", 2, 30)
	prep := func() *Inbox {
		v, _, err := f.s.prepare(t.Context(), f.scope, "U1", "a")
		require.NoError(t, err)
		return v
	}
	require.Nil(t, prep())
	f.manage(t, "update", wire.InboxRequest{Name: "a", EventTypes: []string{"message_edited"}})
	f.write(t, "excluded")
	require.Nil(t, prep())
	require.Equal(t, int64(1), f.state(t).Position.Sequence)
	f.clock.Add(int64(time.Hour / time.Millisecond))
	f.write(t, "first selected")
	require.Nil(t, prep())
	f.clock.Add(29000)
	require.Nil(t, prep())
	f.write(t, "threshold reached")
	require.Len(t, prep().Pending.Entries, 2)
	require.Nil(t, f.state(t).LastCollectedAt)

	f.manage(t, "reset", wire.InboxRequest{Name: "a"})
	f.write(t, "time-first")
	f.clock.Add(29999)
	require.Nil(t, prep())
	f.clock.Add(1)
	require.Len(t, prep().Pending.Entries, 1)
}

func TestProgressOnlyAttachmentAndModePreservation(t *testing.T) {
	f := newDeliveryFixture(t)
	f.manage(t, "update", wire.InboxRequest{Name: "a", EventTypes: []string{"reaction_added"}})
	f.write(t, "excluded")
	b, err := f.s.Collect(t.Context(), f.scope, "U1", "a", 100)
	require.NoError(t, err)
	require.Empty(t, b.Entries)
	f.set(t, "http://127.0.0.1:1", 100, 30)
	require.Equal(t, b.ID, f.state(t).Pending.ID)
	f.deliver(t)
	v := f.state(t)
	require.Nil(t, v.Pending)
	require.Equal(t, b.End, v.Position)
	require.Nil(t, v.Webhook.LastDeliveredAt)
	require.Zero(t, v.Webhook.AttemptCount)
	f.configure(t, "remove", wire.InboxWebhookRequest{})
	f.manage(t, "update", wire.InboxRequest{Name: "a", EventTypes: []string{"message_edited"}})
	f.write(t, "matching")
	b, err = f.s.Collect(t.Context(), f.scope, "U1", "a", 100)
	require.NoError(t, err)
	f.set(t, "http://127.0.0.1:1", 100, 30)
	f.configure(t, "pause", wire.InboxWebhookRequest{})
	_, err = f.s.Collect(t.Context(), f.scope, "U1", "a", 100)
	require.Error(t, err)
	_, err = f.s.Acknowledge(t.Context(), f.scope, "U1", "a", b.AckCursor)
	require.Error(t, err)
	f.configure(t, "remove", wire.InboxWebhookRequest{})
	again, err := f.s.Collect(t.Context(), f.scope, "U1", "a", 1)
	require.NoError(t, err)
	require.Equal(t, b.ID, again.ID)
	require.Equal(t, b.Entries, again.Entries)
	require.NotEqual(t, b.AckCursor, again.AckCursor)
}

func TestFrozenRetryRestartAndSuccess(t *testing.T) {
	f := newDeliveryFixture(t)
	var payloads [][]byte
	var accept atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		payloads = append(payloads, body)
		if !accept.Load() {
			w.Header().Set("Retry-After", "60")
			w.WriteHeader(503)
			return
		}
		var b wire.InboxDelivery
		if json.Unmarshal(body, &b) != nil {
			w.WriteHeader(400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"ack_cursor": b.AckCursor})
	}))
	defer srv.Close()
	f.set(t, srv.URL, 1, 30)
	f.write(t, "frozen body")
	f.deliver(t)
	first := f.state(t)
	require.Equal(t, 1, first.Webhook.AttemptCount)
	require.Equal(t, f.now().Add(time.Minute), *first.Webhook.NextRetryAt)
	require.NotEmpty(t, first.Webhook.Payload)
	f.write(t, "new content must not change retry")
	f.manage(t, "update", wire.InboxRequest{Name: "a", EventTypes: []string{"reaction_added"}})
	f.deliver(t)
	require.Len(t, payloads, 1)
	require.NoError(t, f.s.Store.Close())
	f.open(t)
	f.deliver(t)
	require.Len(t, payloads, 1)
	require.Equal(t, first.Webhook, f.state(t).Webhook)
	f.clock.Add(60000)
	accept.Store(true)
	f.deliver(t)
	require.Len(t, payloads, 2)
	require.Equal(t, payloads[0], payloads[1])
	var body wire.InboxDelivery
	require.NoError(t, json.Unmarshal(payloads[0], &body))
	require.Equal(t, "slack-cli/v1", body.Schema)
	require.Equal(t, "inbox_batch", body.Kind)
	require.Equal(t, "frozen body", body.Items[0].Message.Text)
	done := f.state(t)
	require.Nil(t, done.Pending)
	require.Empty(t, done.Webhook.Payload)
	require.Zero(t, done.Webhook.AttemptCount)
	require.Nil(t, done.Webhook.NextRetryAt)
	require.Empty(t, done.Webhook.LastFailure)
	require.NotNil(t, done.Webhook.LastDeliveredAt)
	require.Equal(t, first.Pending.End, done.Position)
	require.NoError(t, f.s.Store.Close())
	f.open(t)
	require.Equal(t, done.Position, f.state(t).Position)
}

func TestBackoffBoundsAndRetryAfter(t *testing.T) {
	for i, seconds := range []int{5, 10, 20, 40, 80, 160, 300, 300, 300} {
		base := time.Duration(seconds) * time.Second
		require.Equal(t, base/2, retryDelay(i+1, 0))
		require.Equal(t, base, retryDelay(i+1, 1))
		require.Equal(t, base*3/4, retryDelay(i+1, 0.5))
	}
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	require.Equal(t, now.Add(time.Hour), retryAfterTime(now.Add(time.Hour).Format(http.TimeFormat), now))
	for _, bad := range []string{"-1", "tomorrow", "999999999999999999999", ""} {
		require.True(t, retryAfterTime(bad, now).IsZero())
	}
}
