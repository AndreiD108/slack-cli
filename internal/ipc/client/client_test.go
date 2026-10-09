package client

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/config"
	"github.com/AndreiD108/slack-cli/internal/consent"
	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

func socketPath(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "sc")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return filepath.Join(dir, "d.sock")
}

// serve runs h on a fresh socket and returns a client for it.
func serve(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	path := socketPath(t)
	ln, err := net.Listen("unix", path)
	require.NoError(t, err)
	srv := &http.Server{Handler: h, ReadHeaderTimeout: time.Second}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return New(path)
}

func reply(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", wire.ContentTypeJSON)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
}

func asFailure(t *testing.T, err error) *failure.Error {
	t.Helper()
	require.Error(t, err)
	f, ok := err.(*failure.Error) //nolint:errorlint // the client must return the failure itself, unwrapped
	require.True(t, ok, "want *failure.Error, got %T: %v", err, err)
	return f
}

func TestDoSendsHeadersAndDecodes(t *testing.T) {
	var got http.Header
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		wire.WriteJSON(w, http.StatusOK, wire.Reload{Revision: 7})
	})
	var out wire.Reload
	require.NoError(t, c.Do(context.Background(), Call{Method: http.MethodPost, Path: "/x", Body: map[string]int{"a": 1}, ConsentCode: "pass"}, &out))
	assert.Equal(t, uint64(7), out.Revision)
	assert.Equal(t, strconv.Itoa(ipc.Protocol), got.Get(ipc.ProtocolHeader))
	assert.Equal(t, "pass", got.Get(consent.Header))
	assert.Equal(t, wire.ContentTypeJSON, got.Get("Content-Type"))
}

func TestDaemonAbsent(t *testing.T) {
	missing := New(socketPath(t))

	stalePath := socketPath(t)
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: stalePath, Net: "unix"})
	require.NoError(t, err)
	ln.SetUnlinkOnClose(false)
	require.NoError(t, ln.Close())
	stale := New(stalePath)

	for name, c := range map[string]*Client{"missing socket": missing, "refused": stale} {
		t.Run(name, func(t *testing.T) {
			_, err := c.Health(context.Background())
			f := asFailure(t, err)
			assert.Equal(t, failure.Daemon, f.Class)
			assert.Equal(t, "the slack-cli daemon is not running", f.Message)
			assert.Equal(t, config.StartStep(), f.NextStep)
			assert.Equal(t, c.socket, f.Details["socket"])
		})
	}
	// install.sh's daemon_gone matches this message to tell a stopped daemon from a live one.
	script, err := os.ReadFile(filepath.Join("..", "..", "..", "scripts", "install", "install.sh"))
	require.NoError(t, err)
	assert.Contains(t, string(script), `"message":"the slack-cli daemon is not running"`)
}

func TestProtocolMismatch(t *testing.T) {
	tests := []struct {
		theirs string
		next   string
	}{
		{"0", config.RestartStep()},
		{strconv.Itoa(ipc.Protocol + 1), "this slack-cli binary is older than the running daemon; ask the human to reinstall slack-cli so both match"},
	}
	for _, tt := range tests {
		t.Run(tt.theirs, func(t *testing.T) {
			c := serve(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set(ipc.ProtocolHeader, tt.theirs)
				wire.WriteErrorStatus(w, http.StatusUpgradeRequired,
					failure.New(failure.Daemon, "mismatch", "server-side step").
						WithDetails(map[string]any{wire.DetailDaemonVersion: "v9"}))
			})
			_, err := c.Health(context.Background())
			f := asFailure(t, err)
			assert.Equal(t, failure.Daemon, f.Class)
			assert.Equal(t, tt.next, f.NextStep)
			assert.Equal(t, tt.theirs, f.Details["daemon_protocol"])
			assert.Equal(t, ipc.Protocol, f.Details["client_protocol"])
			assert.Equal(t, "v9", f.Details[wire.DetailDaemonVersion])
		})
	}
}

func TestDaemonFailurePassesThrough(t *testing.T) {
	c := serve(t, reply(http.StatusConflict,
		`{"error":{"class":"conflict","message":"already joined","next_step":"read the channel","details":{"channel":"C1"}}}`))
	f := asFailure(t, c.Do(context.Background(), Call{Method: http.MethodGet, Path: "/x"}, nil))
	assert.Equal(t, failure.Conflict, f.Class)
	assert.Equal(t, "already joined", f.Message)
	assert.Equal(t, "read the channel", f.NextStep)
	assert.Equal(t, map[string]any{"channel": "C1"}, f.Details)
}

func TestMalformedReplies(t *testing.T) {
	tests := map[string]struct {
		h       http.HandlerFunc
		class   failure.Class
		message string
	}{
		"plain text error":      {reply(http.StatusBadGateway, "oops"), failure.Daemon, "HTTP 502 without a structured error"},
		"unknown class":         {reply(http.StatusBadRequest, `{"error":{"class":"weird","message":"m","next_step":"n"}}`), failure.Daemon, "without a structured error"},
		"empty next step kept":  {reply(http.StatusNotFound, `{"error":{"class":"not_found","message":"no such channel"}}`), failure.NotFound, "no such channel"},
		"invalid json success":  {reply(http.StatusOK, "{"), failure.Daemon, "does not decode"},
		"wrong shape success":   {reply(http.StatusOK, `{"revision":"x"}`), failure.Daemon, "does not decode"},
		"connection cut midway": {hangUp, failure.Daemon, "connection to the daemon broke"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			c := serve(t, tt.h)
			f := asFailure(t, func() error { _, err := c.Reload(context.Background()); return err }())
			assert.Equal(t, tt.class, f.Class)
			assert.Contains(t, f.Message, tt.message)
			assert.NotEmpty(t, f.NextStep)
		})
	}
}

func hangUp(w http.ResponseWriter, _ *http.Request) {
	conn, _, err := http.NewResponseController(w).Hijack()
	if err == nil {
		_ = conn.Close()
	}
}

func TestTimeoutAndCancel(t *testing.T) {
	block := make(chan struct{})
	t.Cleanup(func() { close(block) })
	c := serve(t, func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-block:
		case <-r.Context().Done():
		}
	})

	c.timeout = 50 * time.Millisecond
	f := asFailure(t, c.Do(context.Background(), Call{Method: http.MethodGet, Path: "/slow"}, nil))
	assert.Equal(t, failure.Daemon, f.Class)
	assert.Contains(t, f.Message, "did not answer GET /slow within 50ms")
	assert.Equal(t, config.RestartStep(), f.NextStep)

	c.timeout = DefaultTimeout
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	err := c.Do(ctx, Call{Method: http.MethodGet, Path: "/slow"}, nil)
	assert.Equal(t, failure.Canceled, failure.From(err).Class)
}

func TestStalledErrorBody(t *testing.T) {
	block := make(chan struct{})
	t.Cleanup(func() { close(block) })
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", wire.ContentTypeJSON)
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":`))
		_ = http.NewResponseController(w).Flush()
		select {
		case <-block:
		case <-r.Context().Done():
		}
	})
	call := Call{Method: http.MethodGet, Path: "/stall"}

	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	assert.Equal(t, failure.Canceled, failure.From(c.Do(ctx, call, nil)).Class)

	ctx, cancel = context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	assert.Equal(t, failure.Canceled, failure.From(c.Stream(ctx, call, func([]byte) error { return nil })).Class)

	// signal.NotifyContext cancels with a cause that does not wrap Canceled.
	sctx, scancel := context.WithCancelCause(context.Background())
	time.AfterFunc(50*time.Millisecond, func() { scancel(errors.New("interrupt signal received")) })
	assert.Equal(t, failure.Canceled, failure.From(c.Stream(sctx, call, func([]byte) error { return nil })).Class)

	c.timeout = 50 * time.Millisecond
	f := asFailure(t, c.Do(context.Background(), call, nil))
	assert.Contains(t, f.Message, "did not answer GET /stall within 50ms")
}

func TestStream(t *testing.T) {
	c := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", wire.ContentTypeNDJSON)
		_, _ = w.Write([]byte("{\"kind\":\"a\"}\n\n{\"kind\":\"b\"}\n"))
	})
	var lines []string
	err := c.Stream(context.Background(), Call{Method: http.MethodGet, Path: "/s"}, func(line []byte) error {
		lines = append(lines, string(line))
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"{\"kind\":\"a\"}\n", "{\"kind\":\"b\"}\n"}, lines)
}

func TestStreamFailures(t *testing.T) {
	ndjson := func(body string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", wire.ContentTypeNDJSON)
			_, _ = w.Write([]byte(body))
		}
	}
	tests := map[string]struct {
		h       http.HandlerFunc
		message string
	}{
		"truncated record": {ndjson("{\"kind\":\"a\"}\n{\"kin"), "connection to the daemon broke"},
		"not ndjson":       {reply(http.StatusOK, "{}"), "instead of NDJSON"},
		"error reply":      {reply(http.StatusServiceUnavailable, `{"error":{"class":"daemon","message":"hydrating","next_step":"wait"}}`), "hydrating"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			c := serve(t, tt.h)
			err := c.Stream(context.Background(), Call{Method: http.MethodGet, Path: "/s"}, func([]byte) error { return nil })
			f := asFailure(t, err)
			assert.Equal(t, failure.Daemon, f.Class)
			assert.Contains(t, f.Message, tt.message)
		})
	}
}

func TestStreamStopsOnCallbackError(t *testing.T) {
	c := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", wire.ContentTypeNDJSON)
		_, _ = w.Write([]byte("{\"kind\":\"a\"}\n{\"kind\":\"b\"}\n"))
	})
	stop := failure.New(failure.Internal, "stdout closed", "rerun")
	calls := 0
	err := c.Stream(context.Background(), Call{Method: http.MethodGet, Path: "/s"}, func([]byte) error {
		calls++
		return stop
	})
	assert.Same(t, stop, err)
	assert.Equal(t, 1, calls)
}
