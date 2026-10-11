//go:build integration

package httpapi_test

import (
	"bytes"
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
	"github.com/AndreiD108/slack-cli/internal/consent"
	"github.com/AndreiD108/slack-cli/internal/daemon/httpapi"
	"github.com/AndreiD108/slack-cli/internal/failure"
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

// smokeMux serves the smoke routes for one login, acme, bound to srv with
// consent code "ok".
func smokeMux(t *testing.T, srv *fakeslack.Server) *http.ServeMux {
	t.Helper()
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
	httpapi.SmokeRoutes(mux, sessions, noFeed{})
	return mux
}

type noFeed struct{}

func (noFeed) DropFeed(*session.Runtime) bool                { return false }
func (noFeed) FeedFrames(*session.Runtime) []json.RawMessage { return nil }

func TestSmokeCallForwardsAllowedMethodsWithConsent(t *testing.T) {
	srv := fakeslack.New(smokeXOXC, smokeXOXD)
	t.Cleanup(srv.Close)
	srv.Reply("conversations.join", []byte(`{"ok":true,"channel":{"id":"C1"}}`))
	mux := smokeMux(t, srv)

	call := func(code string, body wire.SmokeCall) *httptest.ResponseRecorder {
		raw, err := json.Marshal(body)
		require.NoError(t, err)
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, wire.PathSmokeCall, bytes.NewReader(raw))
		if code != "" {
			req.Header.Set(consent.Header, code)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}
	join := wire.SmokeCall{Method: "conversations.join", Params: map[string]string{"channel": "C1"}}

	assert.Equal(t, http.StatusForbidden, call("", join).Code, "no consent code")
	assert.Equal(t, http.StatusForbidden, call("wrong", join).Code)
	assert.Equal(t, http.StatusBadRequest, call("ok", wire.SmokeCall{Method: "users.admin.setInactive"}).Code, "not on the allow-list")
	assert.Empty(t, srv.Requests(), "refused calls never reach Slack")

	rec := call("ok", join)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"ok":true,"channel":{"id":"C1"}}`, rec.Body.String())
	reqs := srv.RequestsFor("conversations.join")
	require.Len(t, reqs, 1)
	assert.Equal(t, "C1", reqs[0].Form.Get("channel"))

	for _, method := range []string{"drafts.list", "drafts.info", "drafts.create", "drafts.update", "drafts.delete", "files.delete"} {
		code := "draft_has_conflict"
		if method == "files.delete" {
			code = "file_deleted"
		}
		srv.Reply(method, []byte(`{"ok":false,"error":"`+code+`"}`))
		body := wire.SmokeCall{Method: method, Params: map[string]string{"client_last_updated_ts": "1700000000.123456"}}
		assert.Equal(t, http.StatusForbidden, call("", body).Code)
		assert.Empty(t, srv.RequestsFor(method))
		response := call("ok", body)
		var envelope wire.ErrorEnvelope
		require.NoError(t, json.Unmarshal(response.Body.Bytes(), &envelope))
		assert.Equal(t, failure.Remote, envelope.Error.Class)
		assert.Equal(t, code, envelope.Error.Details["slack_code"])
		requests := srv.RequestsFor(method)
		require.Len(t, requests, 1)
		assert.Equal(t, "1700000000.123456", requests[0].Form.Get("client_last_updated_ts"))
	}
}
