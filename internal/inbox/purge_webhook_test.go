package inbox

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/store"
)

func TestAgePurgeDropsAFrozenWebhookDelivery(t *testing.T) {
	f := newDeliveryFixture(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "60")
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	f.set(t, srv.URL, 1, 30)
	f.write(t, "frozen body")
	f.deliver(t)
	frozen := f.state(t)
	require.NotEmpty(t, frozen.Webhook.Payload)
	require.Equal(t, 1, frozen.Webhook.AttemptCount)

	require.NoError(t, f.s.Store.WriteTeam(t.Context(), f.scope, func(tx *store.TeamTx) error {
		if _, err := tx.PurgeOlder(store.Cutoffs{Member: "1700000500.000000", Unjoined: "1700000500.000000"}); err != nil {
			return err
		}
		n, err := InvalidatePurged(tx)
		assert.Equal(t, 1, n)
		return err
	}))

	v := f.state(t)
	assert.Nil(t, v.Pending)
	assert.Empty(t, v.Webhook.Payload, "the frozen payload of a purged message is not retried")
	assert.Zero(t, v.Webhook.AttemptCount)
	assert.Nil(t, v.Webhook.NextRetryAt)
	assert.NotEqual(t, frozen.Webhook.Generation, v.Webhook.Generation, "an in-flight send of the old payload is fenced")
	assert.Equal(t, frozen.Position, v.Position, "acknowledged progress stays")
}
