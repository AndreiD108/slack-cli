//go:build integration

package session_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/auth"
	"github.com/AndreiD108/slack-cli/internal/fakeslack"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/session"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
	"github.com/AndreiD108/slack-cli/internal/store"
)

const (
	xoxc = "xoxc-9999-expiry"
	xoxd = "xoxd-Expiry/Cookie=="
)

type machine struct{}

var machineID = auth.MachineID{Source: "linux-machine-id", Value: "expiry-test"}

func (machine) Preferred(context.Context) (auth.MachineID, error)      { return machineID, nil }
func (machine) Pinned(context.Context, string) (auth.MachineID, error) { return machineID, nil }

func TestInvalidAuthExpiresLoginAndFailsNextCommand(t *testing.T) {
	srv := fakeslack.New(xoxc, xoxd)
	t.Cleanup(srv.Close)
	srv.ServeFixtures()

	am := auth.NewManager(auth.NewStore(auth.StoreOptions{Dir: filepath.Join(t.TempDir(), "c"), Machines: machine{}}))
	v, err := auth.NewConsentVerifier(rand.Reader, "ok")
	require.NoError(t, err)
	_, err = am.Put(t.Context(), auth.NewLogin{
		Name: "acme", Workspace: "acme-fixture.slack.com", TeamID: "T0000000001", UserID: "U0000000001",
		XOXC: xoxc, XOXD: xoxd, Consent: v,
	})
	require.NoError(t, err)

	db, err := store.Open(t.Context(), store.Options{Dir: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	m := session.New(ctx, session.Options{
		Auth:  am,
		Store: db,
		Log:   slog.New(slog.NewTextHandler(io.Discard, nil)),
		NewClient: func(o slackapi.Options) *slackapi.Client {
			o.BaseURL, o.Interval = srv.URL, time.Millisecond
			return slackapi.New(o)
		},
	})
	t.Cleanup(func() {
		cancel()
		m.Close()
	})
	stopped := make(chan error, 1)
	m.Register("poller", func(ctx context.Context, rt *session.Runtime) error {
		for {
			if _, err := rt.Client().AuthTest(ctx); err != nil {
				stopped <- err
				<-ctx.Done()
				return ctx.Err()
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(5 * time.Millisecond):
			}
		}
	})
	_, err = m.Reload(t.Context())
	require.NoError(t, err)

	api := httptest.NewServer(m.Route(func(w http.ResponseWriter, _ *http.Request, rt *session.Runtime) {
		wire.WriteJSON(w, http.StatusOK, map[string]string{"login": rt.Name()})
	}))
	t.Cleanup(api.Close)
	reads := httptest.NewServer(m.ReadRoute(func(w http.ResponseWriter, _ *http.Request, rt *session.Runtime) {
		wire.WriteJSON(w, http.StatusOK, map[string]string{"login": rt.Name()})
	}))
	t.Cleanup(reads.Close)
	status, _ := get(t, api.URL)
	assert.Equal(t, http.StatusOK, status)

	srv.Inject("auth.test", fakeslack.SlackError("invalid_auth"))
	select {
	case err := <-stopped:
		require.ErrorIs(t, err, slackapi.ErrSessionInvalid)
	case <-time.After(5 * time.Second):
		t.Fatal("service never saw the rejection")
	}

	status, body := get(t, api.URL)
	assert.Equal(t, http.StatusUnauthorized, status)
	var env wire.ErrorEnvelope
	require.NoError(t, json.Unmarshal(body, &env))
	assert.Equal(t, "auth", string(env.Error.Class))
	assert.Equal(t, "ask the human to run `slack-cli auth login acme-fixture.slack.com`; agents cannot log in", env.Error.NextStep)
	status, _ = get(t, reads.URL)
	assert.Equal(t, http.StatusOK, status, "archive reads admit the expired login")

	require.Eventually(t, func() bool {
		reg, err := am.Load(t.Context())
		return err == nil && reg.Find("acme").Expired != nil
	}, 2*time.Second, 10*time.Millisecond)
	reg, _ := am.Load(t.Context())
	assert.Equal(t, "invalid_auth", reg.Find("acme").Expired.Reason)
	assert.Equal(t, uint64(1), reg.Find("acme").Expired.Generation)
}

func get(t *testing.T, url string) (int, []byte) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
	require.NoError(t, err)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, body
}
