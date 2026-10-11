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
	"github.com/stretchr/testify/require"
)

func TestSuccessfulResponseFencedBeforeFinalization(t *testing.T) {
	for _, op := range []string{"set", "remove", "reset", "delete-recreate"} {
		t.Run(op, func(t *testing.T) {
			f := newDeliveryFixture(t)
			receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var b wire.InboxDelivery
				if json.NewDecoder(r.Body).Decode(&b) != nil {
					w.WriteHeader(400)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]string{"ack_cursor": b.AckCursor})
			}))
			defer receiver.Close()
			f.set(t, receiver.URL, 1, 30)
			f.write(t, "old batch")
			old, delay, err := f.s.prepare(t.Context(), f.scope, "U1", "a")
			require.NoError(t, err)
			require.NotNil(t, old)
			body := wire.InboxDelivery{Schema: "slack-cli/v1", Kind: "inbox_batch", InboxBatch: wire.InboxBatch{Name: "a", BatchID: old.Pending.ID, AckCursor: old.Pending.AckCursor}}
			payload, err := json.Marshal(body)
			require.NoError(t, err)
			failed, retry := postDelivery(t.Context(), receiver.URL, "", payload, old.Pending.AckCursor, f.now)
			require.Empty(t, failed)
			// The response has arrived, but configuration wins the writer slot before finalization.
			switch op {
			case "set":
				f.set(t, receiver.URL, 2, 30)
			case "remove":
				f.configure(t, "remove", wire.InboxWebhookRequest{})
			case "reset":
				f.manage(t, "reset", wire.InboxRequest{Name: "a"})
				f.write(t, "new batch")
				_, _, err = f.s.prepare(t.Context(), f.scope, "U1", "a")
				require.NoError(t, err)
			case "delete-recreate":
				f.manage(t, "delete", wire.InboxRequest{Name: "a"})
				f.manage(t, "create", wire.InboxRequest{Name: "a"})
				f.set(t, receiver.URL, 1, 30)
				f.write(t, "recreated batch")
				_, _, err = f.s.prepare(t.Context(), f.scope, "U1", "a")
				require.NoError(t, err)
			}
			current := f.state(t)
			require.NotNil(t, current.Pending)
			require.NoError(t, f.s.completeDelivery(t.Context(), f.scope, "U1", *old, failed, delay, retry))
			require.Equal(t, current, f.state(t), "stale success must not change progress, pending authority or diagnostics")
			require.NoError(t, f.s.completeDelivery(t.Context(), f.scope, "U1", *old, "HTTP 503", delay, f.now().Add(time.Hour)))
			require.Equal(t, current, f.state(t), "stale failure must not overwrite retry state")
		})
	}
}

func TestRequestTimeoutPersistsFailureAndReplaysAfterRestart(t *testing.T) {
	original := webhookClient
	webhookClient = &http.Client{Timeout: 50 * time.Millisecond, Transport: original.Transport, CheckRedirect: original.CheckRedirect}
	defer func() { webhookClient = original }()
	f := newDeliveryFixture(t)
	var accept atomic.Bool
	received := make(chan []byte, 2)
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		payload, _ := io.ReadAll(r.Body)
		received <- payload
		if !accept.Load() {
			<-r.Context().Done()
			return
		}
		var b wire.InboxDelivery
		if json.Unmarshal(payload, &b) != nil {
			w.WriteHeader(400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"ack_cursor": b.AckCursor})
	}))
	defer receiver.Close()
	f.set(t, receiver.URL, 1, 30)
	f.write(t, "timeout payload")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f.s.deliver(ctx, f.scope, "U1", "a", f.render)
	require.NoError(t, ctx.Err())
	first := <-received
	state := f.state(t)
	require.NotEmpty(t, state.Webhook.LastFailure)
	require.Equal(t, 1, state.Webhook.AttemptCount)
	require.Equal(t, f.now().Add(5*time.Second), *state.Webhook.NextRetryAt)
	require.Equal(t, first, state.Webhook.Payload)
	require.Zero(t, state.Position.Sequence)
	require.NoError(t, f.s.Store.Close())
	f.open(t)
	require.Equal(t, state, f.state(t))
	f.deliver(t)
	require.Empty(t, received)
	f.clock.Add(5000)
	accept.Store(true)
	f.deliver(t)
	require.Equal(t, first, <-received)
	done := f.state(t)
	require.Nil(t, done.Pending)
	require.Empty(t, done.Webhook.Payload)
	require.Equal(t, state.Pending.End, done.Position)
	require.Empty(t, done.Webhook.LastFailure)
	require.Zero(t, done.Webhook.AttemptCount)
	require.Nil(t, done.Webhook.NextRetryAt)
	require.NotNil(t, done.Webhook.LastDeliveredAt)
}
