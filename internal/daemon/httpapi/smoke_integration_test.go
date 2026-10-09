//go:build integration

package httpapi_test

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
	"github.com/AndreiD108/slack-cli/internal/daemon/httpapi"
	"github.com/AndreiD108/slack-cli/internal/fakeslack"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/session"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
	"github.com/AndreiD108/slack-cli/internal/store"
)

const (
	smokeXOXC = "xoxc-7777-smoke"
	smokeXOXD = "xoxd-Smoke/Cookie=="
)

type machine struct{}

var machineID = auth.MachineID{Source: "linux-machine-id", Value: "smoke-route-test"}

func (machine) Preferred(context.Context) (auth.MachineID, error)      { return machineID, nil }
func (machine) Pinned(context.Context, string) (auth.MachineID, error) { return machineID, nil }

func TestSmokeBootstrapReturnsEveryRawPage(t *testing.T) {
	srv := fakeslack.New(smokeXOXC, smokeXOXD)
	t.Cleanup(srv.Close)
	srv.ServeFixtures()

	am := auth.NewManager(auth.NewStore(auth.StoreOptions{Dir: filepath.Join(t.TempDir(), "c"), Machines: machine{}}))
	v, err := auth.NewConsentVerifier(rand.Reader, "ok")
	require.NoError(t, err)
	_, err = am.Put(t.Context(), auth.NewLogin{
		Name: "acme", Workspace: "acme-fixture.slack.com", TeamID: "T0000000001", UserID: "U0000000001",
		XOXC: smokeXOXC, XOXD: smokeXOXD, Consent: v,
	})
	require.NoError(t, err)
	db, err := store.Open(t.Context(), store.Options{Dir: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	sessions := session.New(t.Context(), session.Options{
		Auth:  am,
		Store: db,
		Log:   slog.New(slog.NewTextHandler(io.Discard, nil)),
		NewClient: func(o slackapi.Options) *slackapi.Client {
			o.BaseURL, o.Interval = srv.URL, time.Millisecond
			return slackapi.New(o)
		},
	})
	t.Cleanup(sessions.Close)
	_, err = sessions.Reload(t.Context())
	require.NoError(t, err)

	mux := http.NewServeMux()
	httpapi.SmokeRoutes(mux, sessions)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, wire.PathSmokeBootstrap, nil))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var reply wire.SmokeBootstrap
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &reply))
	assert.JSONEq(t, string(fakeslack.Fixture("auth.test.json")), string(reply.AuthTest))
	require.Len(t, reply.Conversations, 1)
	assert.JSONEq(t, string(fakeslack.Fixture("conversations.list.json")), string(reply.Conversations[0]))
	require.Len(t, reply.Users, 2, "both users.list pages")
	assert.JSONEq(t, string(fakeslack.Fixture("users.list.page2.json")), string(reply.Users[1]))
}
