//go:build integration

package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/config"
	"github.com/AndreiD108/slack-cli/internal/daemon/httpapi"
	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc"
	"github.com/AndreiD108/slack-cli/internal/ipc/client"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

func TestRunServesHealthAndReload(t *testing.T) {
	path := socketEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, quietOptions()) }()

	c := client.New(path)
	var health wire.Health
	require.Eventually(t, func() bool {
		var err error
		health, err = c.Health(context.Background())
		return err == nil
	}, 5*time.Second, 10*time.Millisecond)
	assert.Equal(t, "test", health.Version)
	assert.Equal(t, ipc.Protocol, health.Protocol)

	for range 2 {
		r, err := c.Reload(context.Background())
		require.NoError(t, err)
		assert.Equal(t, uint64(0), r.Generation)
	}

	cancel()
	require.NoError(t, <-done)
	_, err := c.Health(context.Background())
	f := failure.From(err)
	assert.Equal(t, failure.Daemon, f.Class)
	assert.Equal(t, config.StartStep(), f.NextStep)
}

type testServer struct {
	client *client.Client
	stop   context.CancelFunc
	wait   func() error
}

func startServer(t *testing.T, routes func(*http.ServeMux)) *testServer {
	t.Helper()
	path := filepath.Join(filepath.Dir(socketEnv(t)), "t.sock")
	ln, err := ipc.Listen(path)
	require.NoError(t, err)
	mux := http.NewServeMux()
	routes(mux)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, ln, httpapi.Handler(mux, "test")) }()
	s := &testServer{client: client.New(path), stop: cancel, wait: sync.OnceValue(func() error { return <-done })}
	t.Cleanup(func() {
		cancel()
		_ = s.wait()
	})
	return s
}

// TestStreamFlushesEachLine fails unless every record reaches the client
// before the server writes the next one: the server waits for the client to
// acknowledge each line.
func TestStreamFlushesEachLine(t *testing.T) {
	ack := make(chan struct{})
	s := startServer(t, func(mux *http.ServeMux) {
		mux.Handle("GET /v1/test/stream", httpapi.Streaming(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			out := httpapi.NDJSON(w)
			for i := range 3 {
				if err := out.Write("tick", map[string]int{"n": i}); err != nil {
					return
				}
				select {
				case <-ack:
				case <-time.After(5 * time.Second):
					return
				case <-r.Context().Done():
					return
				}
			}
		})))
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var got []int
	err := s.client.Stream(ctx, client.Call{Method: http.MethodGet, Path: "/v1/test/stream"}, func(line []byte) error {
		var rec struct {
			Kind string `json:"kind"`
			N    int    `json:"n"`
		}
		require.NoError(t, json.Unmarshal(line, &rec))
		assert.Equal(t, "tick", rec.Kind)
		got = append(got, rec.N)
		ack <- struct{}{}
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, []int{0, 1, 2}, got)
}

func TestStreamPanicAfterRecordFailsTheClient(t *testing.T) {
	s := startServer(t, func(mux *http.ServeMux) {
		mux.Handle("GET /v1/test/stream", httpapi.Streaming(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_ = httpapi.NDJSON(w).Write("tick", nil)
			panic("boom")
		})))
	})
	var lines []string
	err := s.client.Stream(context.Background(), client.Call{Method: http.MethodGet, Path: "/v1/test/stream"},
		func(line []byte) error { lines = append(lines, string(line)); return nil })
	assert.Equal(t, []string{"{\"kind\":\"tick\"}\n"}, lines)
	f := failure.From(err)
	assert.Equal(t, failure.Daemon, f.Class)
	assert.Contains(t, f.Message, "connection to the daemon broke")
}

func TestShutdownEndsStreamsAndDrainsFiniteRequests(t *testing.T) {
	slowStarted := make(chan struct{})
	s := startServer(t, func(mux *http.ServeMux) {
		mux.Handle("GET /v1/test/stream", httpapi.Streaming(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			out := httpapi.NDJSON(w)
			_ = out.Write("open", nil)
			<-r.Context().Done()
		})))
		mux.HandleFunc("GET /v1/test/slow", func(w http.ResponseWriter, _ *http.Request) {
			close(slowStarted)
			time.Sleep(300 * time.Millisecond)
			wire.WriteJSON(w, http.StatusOK, wire.Reload{Generation: 42})
		})
	})

	opened := make(chan struct{})
	streamDone := make(chan error, 1)
	go func() {
		streamDone <- s.client.Stream(context.Background(), client.Call{Method: http.MethodGet, Path: "/v1/test/stream"},
			func([]byte) error { close(opened); return nil })
	}()
	<-opened

	slowDone := make(chan error, 1)
	var slow wire.Reload
	go func() {
		slowDone <- s.client.Do(context.Background(), client.Call{Method: http.MethodGet, Path: "/v1/test/slow"}, &slow)
	}()
	<-slowStarted

	start := time.Now()
	s.stop()
	select {
	case err := <-streamDone:
		require.NoError(t, err, "a stream ended by shutdown closes cleanly")
	case <-time.After(2 * time.Second):
		t.Fatal("stream not ended by shutdown")
	}
	require.NoError(t, <-slowDone, "in-flight finite request finishes during shutdown")
	assert.Equal(t, uint64(42), slow.Generation)
	require.NoError(t, s.wait())
	assert.Less(t, time.Since(start), shutdownGrace)
}
