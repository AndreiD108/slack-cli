package httpapi

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

// windowed serves health, sync status, the purge route, a read that blocks
// until release, and a stream that reports why it ended.
func windowed(w *Window, release <-chan struct{}, entered chan<- struct{}, streamEnd chan<- bool) http.Handler {
	mux := http.NewServeMux()
	(&Lifecycle{Version: "v", Started: time.Now(), Reload: zero, Purging: w.Closed}).Routes(mux)
	ok := func(rw http.ResponseWriter, _ *http.Request) { rw.WriteHeader(http.StatusOK) }
	mux.HandleFunc("GET "+wire.PathSyncStatus, ok)
	mux.HandleFunc("POST "+wire.PathSyncPurge, ok)
	mux.HandleFunc("GET /read", func(rw http.ResponseWriter, _ *http.Request) {
		entered <- struct{}{}
		<-release
		rw.WriteHeader(http.StatusOK)
	})
	mux.Handle("GET /stream", Streaming(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		entered <- struct{}{}
		<-r.Context().Done()
		streamEnd <- Purged(r.Context())
	})))
	return Handler(mux, "v", w)
}

func TestWindowRefusesDrainsAndReopens(t *testing.T) {
	w := &Window{}
	release, entered, streamEnd := make(chan struct{}), make(chan struct{}, 2), make(chan bool, 1)
	h := windowed(w, release, entered, streamEnd)

	readDone := make(chan int, 1)
	go func() { readDone <- do(t, h, http.MethodGet, "/read", current).Code }()
	go do(t, h, http.MethodGet, "/stream", current)
	<-entered
	<-entered

	require.True(t, w.Close())
	assert.False(t, w.Close(), "one purge at a time")
	select {
	case purged := <-streamEnd:
		assert.True(t, purged, "an admitted stream ends with the purge as its cause")
	case <-time.After(5 * time.Second):
		t.Fatal("stream did not end when the window closed")
	}

	drained := make(chan struct{})
	go func() { w.Drain(); close(drained) }()
	select {
	case <-drained:
		t.Fatal("drain returned while a read was in flight")
	case <-time.After(50 * time.Millisecond):
	}

	for _, r := range []struct{ method, path string }{
		{http.MethodGet, "/read"}, {http.MethodGet, "/stream"}, {http.MethodPost, wire.PathSyncPurge},
	} {
		rec := do(t, h, r.method, r.path, current)
		body := errorBody(t, rec)
		assert.Equal(t, failure.Daemon, body.Class, r.path)
		assert.Equal(t, "archive purge in progress", body.Message, r.path)
		assert.Equal(t, "retry in 30 seconds", body.NextStep, r.path)
	}
	assert.Equal(t, http.StatusOK, do(t, h, http.MethodGet, wire.PathSyncStatus, current).Code, "sync status stays open")
	rec := do(t, h, http.MethodGet, wire.PathHealth, current)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `"purging":true`)

	close(release)
	assert.Equal(t, http.StatusOK, <-readDone, "an admitted read completes")
	select {
	case <-drained:
	case <-time.After(5 * time.Second):
		t.Fatal("drain did not return after the read finished")
	}

	w.Open()
	assert.Equal(t, http.StatusOK, do(t, h, http.MethodPost, wire.PathSyncPurge, current).Code)
	go do(t, h, http.MethodGet, "/read", current)
	<-entered
	assert.False(t, w.Closed())
}
