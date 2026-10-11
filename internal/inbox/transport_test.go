package inbox

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AndreiD108/slack-cli/internal/auth"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/stretchr/testify/require"
)

func TestWebhookSecurityAndValidation(t *testing.T) {
	q := wire.InboxWebhookRequest{Name: "a", URL: "https://receiver.example/events", BatchSize: 100, MaxWaitSeconds: 30}
	require.NoError(t, ValidateWebhook("set", q))
	for _, url := range []string{"http://receiver.example/events", "http://127.0.0.1.receiver.example/", "https://user:secret@receiver.example/", "file:///test", "https://receiver.example/#fragment", "http://2130706433/"} {
		bad := q
		bad.URL = url
		require.Error(t, ValidateWebhook("set", bad))
	}
	for _, url := range []string{"http://localhost:1234/events", "http://127.0.0.2/", "http://[::1]/"} {
		good := q
		good.URL = url
		require.NoError(t, ValidateWebhook("set", good))
	}
	bad := q
	bad.BatchSize = 0
	require.Error(t, ValidateWebhook("set", bad))
	bad = q
	bad.MaxWaitSeconds = 0
	require.Error(t, ValidateWebhook("set", bad))
	bad = q
	bad.Bearer = "secret\r\nInjected: yes"
	require.Error(t, ValidateWebhook("set", bad))
	f := newDeliveryFixture(t)
	q.Bearer = "synthetic-private-bearer"
	f.configure(t, "set", q)
	stored := f.state(t)
	require.NotContains(t, string(stored.Webhook.Secret), q.Bearer)
	plain, err := auth.OpenSecret(t.Context(), secretBinding(stored), stored.Webhook.Secret)
	require.NoError(t, err)
	require.Equal(t, q.Bearer, string(plain))
	_, err = auth.OpenSecret(t.Context(), "another inbox", stored.Webhook.Secret)
	require.Error(t, err)
	reply, err := f.s.Manage(t.Context(), f.scope, "U1", "list", wire.InboxRequest{})
	require.NoError(t, err)
	data, err := json.Marshal(reply)
	require.NoError(t, err)
	require.NotContains(t, string(data), q.Bearer)
	require.NotContains(t, string(data), "Ciphertext")
	require.True(t, reply.(wire.InboxesReply).Items[0].Webhook.Authenticated)
}

func TestReceiverProtocolRefusesInvalidAcknowledgements(t *testing.T) {
	for _, tc := range []struct {
		name              string
		status            int
		body, contentType string
	}{
		{"missing", 200, `{}`, "application/json"},
		{"mismatch", 200, `{"ack_cursor":"another"}`, "application/json"},
		{"malformed", 200, `{`, "application/json"},
		{"trailing", 200, `{"ack_cursor":"token"} {}`, "application/json"},
		{"permanent", 400, `{"ack_cursor":"token"}`, "application/json"},
		{"empty", 204, ``, "application/json"},
		{"wrong media", 200, `{"ack_cursor":"token"}`, "text/plain"},
		{"too large", 200, strings.Repeat(" ", 65537), "application/json"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", tc.contentType)
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer srv.Close()
			failed, _ := postDelivery(t.Context(), srv.URL, "", []byte(`{}`), "token", time.Now)
			require.NotEmpty(t, failed)
		})
	}
}

func TestNoRedirectOrCredentialForwarding(t *testing.T) {
	var target atomic.Int64
	redirected := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { target.Add(1) }))
	defer redirected.Close()
	headers := make(chan http.Header, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		headers <- r.Header.Clone()
		http.Redirect(w, r, redirected.URL, http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	failed, _ := postDelivery(t.Context(), srv.URL, "synthetic-bearer", []byte(`{}`), "token", time.Now)
	require.NotEmpty(t, failed)
	require.Zero(t, target.Load())
	got := <-headers
	require.Equal(t, "Bearer synthetic-bearer", got.Get("Authorization"))
	require.Empty(t, got.Get("Cookie"))
	require.Empty(t, got.Get("X-Consent-Code"))
	require.Empty(t, got.Get("X-Slack-CLI-Login"))
}

func TestLostResponseAndTimeoutKeepWork(t *testing.T) {
	for _, lost := range []bool{true, false} {
		t.Run(map[bool]string{true: "lost", false: "timeout"}[lost], func(t *testing.T) {
			f := newDeliveryFixture(t)
			received := make(chan struct{}, 1)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				received <- struct{}{}
				if lost {
					c, _, err := w.(http.Hijacker).Hijack()
					if err == nil {
						_ = c.Close()
					}
					return
				}
				<-r.Context().Done()
			}))
			defer srv.Close()
			f.set(t, srv.URL, 1, 30)
			f.write(t, "synthetic")
			ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
			defer cancel()
			f.s.deliver(ctx, f.scope, "U1", "a", f.render)
			<-received
			state := f.state(t)
			require.NotNil(t, state.Pending)
			require.NotEmpty(t, state.Webhook.Payload)
			require.NotNil(t, state.Webhook.NextRetryAt)
			require.Zero(t, state.Position.Sequence)
			require.Equal(t, 15*time.Second, webhookClient.Timeout)
		})
	}
}

func TestCrashReservationSurvivesRestart(t *testing.T) {
	f := newDeliveryFixture(t)
	f.set(t, "http://127.0.0.1:1", 1, 30)
	f.write(t, "synthetic")
	before, _, err := f.s.prepare(t.Context(), f.scope, "U1", "a")
	require.NoError(t, err)
	require.NotNil(t, before)
	require.Equal(t, f.now().Add(20*time.Second), *before.Webhook.NextRetryAt)
	require.NoError(t, f.s.Store.Close())
	f.open(t)
	after, _, err := f.s.prepare(t.Context(), f.scope, "U1", "a")
	require.NoError(t, err)
	require.Nil(t, after)
	require.Equal(t, before.Pending, f.state(t).Pending)
	f.clock.Add(20000)
	after, _, err = f.s.prepare(t.Context(), f.scope, "U1", "a")
	require.NoError(t, err)
	require.Equal(t, 2, after.Webhook.AttemptCount)
	require.Equal(t, before.Pending, after.Pending)
}
