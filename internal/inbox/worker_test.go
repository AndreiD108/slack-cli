package inbox

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/stretchr/testify/require"
)

func startDeliveryWorker(t *testing.T, f *deliveryFixture, render RenderDelivery) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); _ = f.s.Run(ctx, f.scope, "U1", render) }()
	stop := func() {
		cancel()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Error("worker did not stop")
		}
	}
	t.Cleanup(stop)
	return stop
}

func receiveDelivery(t *testing.T, c <-chan wire.InboxDelivery) wire.InboxDelivery {
	t.Helper()
	select {
	case b := <-c:
		return b
	case <-time.After(3 * time.Second):
		t.Fatal("delivery did not arrive")
		return wire.InboxDelivery{}
	}
}

func TestLifecycleCancelsAndFencesInFlightDelivery(t *testing.T) {
	for _, op := range []string{"set", "remove", "pause", "reset", "delete"} {
		t.Run(op, func(t *testing.T) {
			f := newDeliveryFixture(t)
			received := make(chan wire.InboxDelivery, 2)
			release := make(chan struct{})
			canceled := make(chan struct{}, 1)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var b wire.InboxDelivery
				if json.NewDecoder(r.Body).Decode(&b) != nil {
					return
				}
				received <- b
				select {
				case <-r.Context().Done():
					canceled <- struct{}{}
				case <-release:
				}
				<-release
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]string{"ack_cursor": b.AckCursor})
			}))
			defer srv.Close()
			defer close(release)
			f.set(t, srv.URL, 1, 30)
			f.write(t, "synthetic")
			stop := startDeliveryWorker(t, f, f.render)
			b := receiveDelivery(t, received)
			before := f.state(t)
			switch op {
			case "set":
				f.set(t, "http://127.0.0.1:1", 1, 30)
			case "reset", "delete":
				f.manage(t, op, wire.InboxRequest{Name: "a"})
			default:
				f.configure(t, op, wire.InboxWebhookRequest{})
			}
			select {
			case <-canceled:
			case <-time.After(3 * time.Second):
				t.Fatal("active request was not canceled")
			}
			stop()
			if op == "delete" {
				f.manage(t, "create", wire.InboxRequest{Name: "a"})
			}
			after := f.state(t)
			require.Nil(t, after.LastAcknowledgedAt)
			if op == "reset" || op == "delete" {
				require.NotEqual(t, before.Generation, after.Generation)
				require.Nil(t, after.Pending)
			} else {
				require.Equal(t, b.BatchID, after.Pending.ID)
				require.Equal(t, before.Position, after.Position)
			}
		})
	}
}

func TestRenderRacesCannotInstallOrSendStalePayload(t *testing.T) {
	for _, op := range []string{"set", "remove", "reset", "delete"} {
		t.Run(op, func(t *testing.T) {
			f := newDeliveryFixture(t)
			var requests atomic.Int64
			srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { requests.Add(1) }))
			defer srv.Close()
			f.set(t, srv.URL, 1, 30)
			f.write(t, "synthetic")
			entered, release := make(chan struct{}), make(chan struct{})
			render := func(ctx context.Context, b *Batch) (wire.InboxBatch, error) {
				close(entered)
				<-release
				return wire.InboxBatch{Items: []wire.InboxEvent{{EventID: "stale"}}}, nil
			}
			stop := startDeliveryWorker(t, f, render)
			select {
			case <-entered:
			case <-time.After(3 * time.Second):
				t.Fatal("render did not start")
			}
			switch op {
			case "set":
				f.set(t, srv.URL, 1, 30)
			case "reset", "delete":
				f.manage(t, op, wire.InboxRequest{Name: "a"})
			default:
				f.configure(t, op, wire.InboxWebhookRequest{})
			}
			close(release)
			stop()
			require.Zero(t, requests.Load())
			if op != "delete" {
				v := f.state(t)
				if v.Webhook != nil {
					require.Empty(t, v.Webhook.Payload)
				}
			}
		})
	}
}

func TestPausedRetryAndIndependentInboxes(t *testing.T) {
	f := newDeliveryFixture(t)
	received := make(chan wire.InboxDelivery, 10)
	var success atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b wire.InboxDelivery
		if json.NewDecoder(r.Body).Decode(&b) != nil {
			return
		}
		received <- b
		if b.Name == "a" && !success.Load() {
			w.WriteHeader(500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"ack_cursor": b.AckCursor})
	}))
	defer srv.Close()
	f.manage(t, "create", wire.InboxRequest{Name: "b"})
	f.set(t, srv.URL, 1, 30)
	f.configure(t, "set", wire.InboxWebhookRequest{Name: "b", URL: srv.URL, BatchSize: 1, MaxWaitSeconds: 30})
	f.write(t, "synthetic")
	stop := startDeliveryWorker(t, f, f.render)
	one, two := receiveDelivery(t, received), receiveDelivery(t, received)
	require.NotEqual(t, one.Name, two.Name)
	require.Eventually(t, func() bool {
		r, err := f.s.Manage(t.Context(), f.scope, "U1", "get", wire.InboxRequest{Name: "b"})
		return err == nil && r.(wire.InboxReply).Inbox.PendingCount == 0
	}, time.Second, time.Millisecond)
	require.Eventually(t, func() bool { return f.state(t).Webhook.LastFailure != "" }, time.Second, time.Millisecond)
	f.configure(t, "pause", wire.InboxWebhookRequest{})
	paused := f.state(t)
	f.clock.Add(100000)
	f.s.mu.Lock()
	f.s.signalLocked()
	f.s.mu.Unlock()
	// Synchronize with a stopped worker before inspecting retained paused state.
	stop()
	require.Equal(t, paused.Webhook.Payload, f.state(t).Webhook.Payload)
	require.Equal(t, paused.Webhook.NextRetryAt, f.state(t).Webhook.NextRetryAt)
	require.Empty(t, received)
	success.Store(true)
	f.configure(t, "resume", wire.InboxWebhookRequest{})
	stop = startDeliveryWorker(t, f, f.render)
	retry := receiveDelivery(t, received)
	require.Equal(t, paused.Pending.ID, retry.BatchID)
	require.Eventually(t, func() bool { return f.state(t).Pending == nil }, time.Second, time.Millisecond)
	stop()
	require.Zero(t, f.state(t).Webhook.AttemptCount)
}
