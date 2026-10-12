package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

func handler(reload func(context.Context) (uint64, error)) http.Handler {
	mux := http.NewServeMux()
	(&Lifecycle{Version: "v1.2", Started: time.Now().Add(-90 * time.Second), Reload: reload}).Routes(mux)
	mux.HandleFunc("GET /panic", func(http.ResponseWriter, *http.Request) { panic("boom") })
	return Handler(mux, "v1.2", nil)
}

func do(t *testing.T, h http.Handler, method, path, protocol string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(context.Background(), method, path, nil)
	if protocol != "" {
		req.Header.Set(ipc.ProtocolHeader, protocol)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func errorBody(t *testing.T, rec *httptest.ResponseRecorder) wire.ErrorBody {
	t.Helper()
	assert.Equal(t, wire.ContentTypeJSON, rec.Header().Get("Content-Type"))
	var env wire.ErrorEnvelope
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &env))
	assert.NotEmpty(t, env.Error.NextStep)
	return env.Error
}

func zero(context.Context) (uint64, error) { return 0, nil }

var current = strconv.Itoa(ipc.Protocol)

func TestProtocolMismatch(t *testing.T) {
	for _, sent := range []string{"", "0", strconv.Itoa(ipc.Protocol + 1), "one"} {
		t.Run("sent "+sent, func(t *testing.T) {
			rec := do(t, handler(zero), http.MethodGet, wire.PathHealth, sent)
			assert.Equal(t, http.StatusUpgradeRequired, rec.Code)
			assert.Equal(t, current, rec.Header().Get(ipc.ProtocolHeader))
			assert.Equal(t, "slack-cli-protocol/"+current, rec.Header().Get("Upgrade"))
			body := errorBody(t, rec)
			assert.Equal(t, failure.Daemon, body.Class)
			assert.Equal(t, "v1.2", body.Details[wire.DetailDaemonVersion])
		})
	}
}

func TestHealth(t *testing.T) {
	rec := do(t, handler(zero), http.MethodGet, wire.PathHealth, current)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, current, rec.Header().Get(ipc.ProtocolHeader))
	var h wire.Health
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &h))
	assert.Equal(t, "v1.2", h.Version)
	assert.Equal(t, ipc.Protocol, h.Protocol)
	assert.GreaterOrEqual(t, h.UptimeSeconds, int64(90))
	assert.Equal(t, time.UTC, h.StartedAt.Location())
}

func TestReload(t *testing.T) {
	rec := do(t, handler(func(context.Context) (uint64, error) { return 3, nil }), http.MethodPost, wire.PathReload, current)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.JSONEq(t, `{"revision":3}`, rec.Body.String())

	failing := handler(func(context.Context) (uint64, error) {
		return 0, failure.New(failure.Auth, "registry unreadable", "run `slack-cli auth list`")
	})
	rec = do(t, failing, http.MethodPost, wire.PathReload, current)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.Equal(t, failure.Auth, errorBody(t, rec).Class)

	rec = do(t, handler(func(context.Context) (uint64, error) { return 0, errors.New("disk") }), http.MethodPost, wire.PathReload, current)
	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.Equal(t, "disk", errorBody(t, rec).Details["cause"])
}

func TestUnknownEndpointAndMethod(t *testing.T) {
	for _, tt := range []struct{ method, path string }{
		{http.MethodGet, "/v1/nope"},
		{http.MethodGet, wire.PathReload},
	} {
		rec := do(t, handler(zero), tt.method, tt.path, current)
		assert.Equal(t, http.StatusNotFound, rec.Code)
		body := errorBody(t, rec)
		assert.Equal(t, failure.Daemon, body.Class)
		assert.Contains(t, body.Message, tt.method+" "+tt.path)
	}
}

func TestPanicBecomesInternalError(t *testing.T) {
	rec := do(t, handler(zero), http.MethodGet, "/panic", current)
	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	body := errorBody(t, rec)
	assert.Equal(t, failure.Internal, body.Class)
	assert.Equal(t, "boom", body.Details["panic"])
}

func TestPanicAfterReplyStartedAbortsConnection(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /s", func(w http.ResponseWriter, _ *http.Request) {
		_ = NDJSON(w).Write("tick", nil)
		panic("boom")
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/s", nil)
	req.Header.Set(ipc.ProtocolHeader, current)
	assert.PanicsWithValue(t, http.ErrAbortHandler, func() { Handler(mux, "v", nil).ServeHTTP(rec, req) })
	assert.Equal(t, "{\"kind\":\"tick\"}\n", rec.Body.String(), "no error envelope appended to the stream") //nolint:testifylint // byte-exact: nothing may follow the record
	assert.True(t, rec.Flushed, "flush reaches the writer through the commit tracker")
}

func TestStreamingEndsWhenServerStops(t *testing.T) {
	stopping, stop := context.WithCancel(context.Background())
	ended := make(chan struct{})
	h := Streaming(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
		close(ended)
	}))
	req := httptest.NewRequestWithContext(WithStopping(context.Background(), stopping), http.MethodGet, "/s", nil)
	go h.ServeHTTP(httptest.NewRecorder(), req)
	stop()
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("streaming handler did not see the server stop")
	}
}

func TestNDJSONWritesFlushedRecords(t *testing.T) {
	rec := httptest.NewRecorder()
	w := NDJSON(rec)
	require.NoError(t, w.Write("tick", map[string]int{"n": 1}))
	assert.Equal(t, wire.ContentTypeNDJSON, rec.Header().Get("Content-Type"))
	assert.True(t, rec.Flushed)
	assert.JSONEq(t, `{"kind":"tick","n":1}`, rec.Body.String())
	assert.True(t, strings.HasSuffix(rec.Body.String(), "}\n"), "one newline-terminated record")
}
