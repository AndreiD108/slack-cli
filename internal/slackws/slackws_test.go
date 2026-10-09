package slackws

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/fakeslack"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
)

const (
	xoxc = "xoxc-ws"
	xoxd = "xoxd ws/+="
)

type creds struct{ xoxc string }

func (c creds) Session(context.Context) (slackapi.Session, error) {
	return slackapi.Session{Workspace: "ws.slack.com", XOXC: c.xoxc, XOXD: xoxd, Generation: 1}, nil
}

type endpoint struct{ c *slackapi.Client }

func (e endpoint) Fresh(ctx context.Context) (string, http.Header, error) {
	return e.c.WebSocketDial(ctx)
}

func (e endpoint) Reconnect(ctx context.Context, raw string) (string, http.Header, error) {
	return e.c.WebSocketHandshake(ctx, raw, nil)
}

// harness runs Run against a fake socket and records the callbacks.
type harness struct {
	srv  *fakeslack.Server
	sock *fakeslack.Socket
	opts Options

	mu     sync.Mutex
	downs  []error
	lives  int
	frames []Frame
}

func newHarness(t *testing.T, token string) *harness {
	t.Helper()
	srv := fakeslack.New(xoxc, xoxd)
	t.Cleanup(srv.Close)
	h := &harness{srv: srv, sock: srv.ServeSocket()}
	client := slackapi.New(slackapi.Options{Credentials: creds{xoxc: token}, BaseURL: srv.URL, Interval: time.Millisecond})
	h.opts = Options{
		Endpoint:     endpoint{c: client},
		PingInterval: time.Hour,
		Backoff:      func(int) time.Duration { return time.Millisecond },
		OnDown: func(_ context.Context, cause error) error {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.downs = append(h.downs, cause)
			return nil
		},
		OnLive: func(context.Context) { h.mu.Lock(); h.lives++; h.mu.Unlock() },
		OnFrame: func(_ context.Context, f Frame) error {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.frames = append(h.frames, f)
			return nil
		},
		Fatal: func(err error) bool { return errors.Is(err, slackapi.ErrSessionInvalid) },
	}
	return h
}

// start runs Run in the background; the returned func stops it and returns
// Run's error.
func (h *harness) start(t *testing.T) func() error {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, h.opts) }()
	return func() error {
		cancel()
		select {
		case err := <-done:
			return err
		case <-time.After(5 * time.Second):
			t.Fatal("Run did not stop")
			return nil
		}
	}
}

func (h *harness) wait(t *testing.T, cond func() bool) {
	t.Helper()
	require.Eventually(t, func() bool { h.mu.Lock(); defer h.mu.Unlock(); return cond() }, 5*time.Second, 5*time.Millisecond)
}

func TestHelloFramesAndHandshake(t *testing.T) {
	h := newHarness(t, xoxc)
	stop := h.start(t)
	require.NoError(t, h.sock.WaitConnected(t.Context(), 1))
	h.wait(t, func() bool { return h.lives == 1 })

	require.NoError(t, h.sock.Push(t.Context(), map[string]any{"type": "pong", "reply_to": 9}))
	require.NoError(t, h.sock.Push(t.Context(), []any{
		map[string]any{"type": "message", "subtype": "message_changed", "channel": "C1"},
		map[string]any{"ok": true, "reply_to": 1},
		map[string]any{"type": "user_typing"},
	}))
	h.wait(t, func() bool { return len(h.frames) == 2 })
	require.NoError(t, stop())

	assert.Equal(t, "message", h.frames[0].Type)
	assert.Equal(t, "message_changed", h.frames[0].Subtype)
	assert.Contains(t, string(h.frames[0].Raw), `"channel":"C1"`)
	assert.Equal(t, "user_typing", h.frames[1].Type)
	assert.Equal(t, []error{nil}, h.downs, "start counts as down; shutdown does not")
	dial := h.sock.Dials()[0]
	assert.Equal(t, xoxc, dial.Get("token"))
	assert.Equal(t, "T0FAKE-1", dial.Get("gateway_server"))
	assert.Equal(t, "desktop", dial.Get("slack_client"))
}

func TestDropRecordsDownBeforeReconnect(t *testing.T) {
	h := newHarness(t, xoxc)
	var connectsAtDown []int
	down := h.opts.OnDown
	h.opts.OnDown = func(ctx context.Context, cause error) error {
		connectsAtDown = append(connectsAtDown, len(h.sock.Dials()))
		return down(ctx, cause)
	}
	stop := h.start(t)
	require.NoError(t, h.sock.WaitConnected(t.Context(), 1))
	h.sock.Drop()
	require.NoError(t, h.sock.WaitConnected(t.Context(), 2))
	h.wait(t, func() bool { return h.lives == 2 })
	require.NoError(t, stop())
	assert.Equal(t, []int{0, 1}, connectsAtDown)
	require.Len(t, h.downs, 2)
	assert.Error(t, h.downs[1])
}

func TestDropOptionEndsConnectionAndReconnects(t *testing.T) {
	h := newHarness(t, xoxc)
	drop := make(chan struct{}, 1)
	h.opts.Drop = drop
	stop := h.start(t)
	require.NoError(t, h.sock.WaitConnected(t.Context(), 1))
	h.wait(t, func() bool { return h.lives == 1 })
	drop <- struct{}{}
	require.NoError(t, h.sock.WaitConnected(t.Context(), 2))
	h.wait(t, func() bool { return h.lives == 2 })
	require.NoError(t, stop())
	require.Len(t, h.downs, 2)
	assert.ErrorIs(t, h.downs[1], ErrDropped)
}

func TestMissedPongDropsConnection(t *testing.T) {
	h := newHarness(t, xoxc)
	h.opts.PingInterval = 20 * time.Millisecond
	stop := h.start(t)
	require.NoError(t, h.sock.WaitConnected(t.Context(), 1))
	time.Sleep(100 * time.Millisecond)
	h.mu.Lock()
	assert.Len(t, h.downs, 1, "answered pings keep the connection")
	h.mu.Unlock()

	h.sock.Silence(true)
	h.wait(t, func() bool { return len(h.downs) == 2 })
	h.sock.Silence(false)
	require.NoError(t, h.sock.WaitConnected(t.Context(), 2))
	require.NoError(t, stop())
	assert.ErrorIs(t, h.downs[1], ErrMissedPong)
}

func TestReconnectURLTriedFirstAndGoodbyeReconnects(t *testing.T) {
	h := newHarness(t, xoxc)
	stop := h.start(t)
	require.NoError(t, h.sock.WaitConnected(t.Context(), 1))
	again := "ws" + strings.TrimPrefix(h.srv.URL, "http") + "/websocket/?resume=1"
	require.NoError(t, h.sock.Push(t.Context(), map[string]any{"type": "reconnect_url", "url": again}))
	require.NoError(t, h.sock.Push(t.Context(), map[string]any{"type": "goodbye"}))
	require.NoError(t, h.sock.WaitConnected(t.Context(), 2))
	h.wait(t, func() bool { return len(h.downs) == 2 })
	require.NoError(t, stop())

	require.ErrorIs(t, h.downs[1], ErrGoodbye)
	assert.Equal(t, "1", h.sock.Dials()[1].Get("resume"))
	assert.Equal(t, xoxc, h.sock.Dials()[1].Get("token"))
	assert.Len(t, h.srv.RequestsFor("client.getWebSocketURL"), 1, "the reconnect_url replaced a fresh URL")
}

func TestRejectedSessionEndsRun(t *testing.T) {
	h := newHarness(t, "xoxc-wrong")
	err := Run(t.Context(), h.opts)
	require.ErrorIs(t, err, slackapi.ErrSessionInvalid)
}

func TestFrameErrorEndsRun(t *testing.T) {
	h := newHarness(t, xoxc)
	boom := errors.New("boom")
	h.opts.OnFrame = func(context.Context, Frame) error { return boom }
	done := make(chan error, 1)
	go func() { done <- Run(t.Context(), h.opts) }()
	require.NoError(t, h.sock.WaitConnected(t.Context(), 1))
	require.NoError(t, h.sock.Push(t.Context(), map[string]any{"type": "message"}))
	select {
	case err := <-done:
		require.ErrorIs(t, err, boom)
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not stop")
	}
}

func TestHandshakeErrorCarriesNoToken(t *testing.T) {
	srv := fakeslack.New(xoxc, xoxd)
	t.Cleanup(srv.Close)
	r := &runner{opts: Options{}}
	r.opts.defaults()
	_, err := r.handshake(t.Context(), "ws"+strings.TrimPrefix(srv.URL, "http")+"/websocket/?token=xoxc-secret", http.Header{})
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "xoxc-secret")

	_, err = r.handshake(t.Context(), "ws://127.0.0.1:1/?token=xoxc-secret", http.Header{})
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "xoxc-secret")
}

func TestDefaultBackoffBounds(t *testing.T) {
	for n, want := range map[int]time.Duration{1: time.Second, 2: 2 * time.Second, 7: time.Minute, 50: time.Minute} {
		for range 20 {
			d := DefaultBackoff(n)
			assert.GreaterOrEqual(t, d, want/2)
			assert.LessOrEqual(t, d, want)
		}
	}
}
