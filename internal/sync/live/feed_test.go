package live

import (
	"context"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/apply"
	"github.com/AndreiD108/slack-cli/internal/bus"
	"github.com/AndreiD108/slack-cli/internal/coverage"
	"github.com/AndreiD108/slack-cli/internal/fakeslack"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
	"github.com/AndreiD108/slack-cli/internal/store"
	"github.com/AndreiD108/slack-cli/internal/sync/live/slackws"
)

const (
	team = "T0LIVE"
	self = "U0EVT010000" // the member who made testdata/events
	xoxc = "xoxc-live"
	xoxd = "xoxd-live"
	top  = "1700000000.000000"
)

type creds struct{}

func (creds) Session(context.Context) (slackapi.Session, error) {
	return slackapi.Session{Workspace: "live.slack.com", XOXC: xoxc, XOXD: xoxd, Generation: 1}, nil
}

type login struct{ client *slackapi.Client }

func (l login) Name() string             { return "live" }
func (l login) Workspace() string        { return "live.slack.com" }
func (l login) TeamID() string           { return team }
func (l login) UserID() string           { return self }
func (l login) Client() *slackapi.Client { return l.client }
func (l login) Scope() store.Scope       { return store.Scope{TeamID: team, Generation: 1} }

type harness struct {
	t     *testing.T
	store *store.Store
	sock  *fakeslack.Socket
	feed  *Feed

	mu        sync.Mutex
	published []bus.Event
	lives     []bool
	unknown   []string
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	srv := fakeslack.New(xoxc, xoxd)
	t.Cleanup(srv.Close)
	st, err := store.Open(t.Context(), store.Options{Dir: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	require.NoError(t, st.Bind(t.Context(), store.Binding{TeamID: team, Host: "live.slack.com", Login: "live", UserID: self, Generation: 1}))
	h := &harness{t: t, store: st, sock: srv.ServeSocket()}
	b := bus.New()
	b.Subscribe(func(e bus.Event) { h.mu.Lock(); h.published = append(h.published, e); h.mu.Unlock() })
	h.feed = New(login{slackapi.New(slackapi.Options{Credentials: creds{}, BaseURL: srv.URL, Interval: time.Millisecond})}, Options{
		Store:     st,
		Applier:   apply.New(st, b, apply.Slack()),
		Log:       slog.New(slog.DiscardHandler),
		OnLive:    func(live bool) { h.mu.Lock(); h.lives = append(h.lives, live); h.mu.Unlock() },
		OnUnknown: func(c string) { h.mu.Lock(); h.unknown = append(h.unknown, c); h.mu.Unlock() },
		Socket:    slackws.Options{PingInterval: time.Hour, Backoff: func(int) time.Duration { return time.Millisecond }},
	})
	return h
}

// channel stores a joined channel hydrated up to top and stale.
func (h *harness) channel(id string, joined bool) {
	h.t.Helper()
	require.NoError(h.t, h.store.WriteTeam(h.t.Context(), store.Scope{TeamID: team, Generation: 1}, func(tx *store.TeamTx) error {
		if err := tx.UpsertConversation(store.Conversation{ID: id, Kind: store.KindChannel, Name: id, Joined: joined}); err != nil {
			return err
		}
		if err := coverage.BeginPass(tx.Context(), tx.SQL(), team, id, top, tx.Now()); err != nil {
			return err
		}
		return coverage.FinishWindow(tx.Context(), tx.SQL(), team, id, "1690000000.000000", tx.Now())
	}))
}

func (h *harness) start() func() error {
	h.t.Helper()
	ctx, cancel := context.WithCancel(h.t.Context())
	done := make(chan error, 1)
	go func() { done <- h.feed.Run(ctx) }()
	return func() error {
		cancel()
		select {
		case err := <-done:
			return err
		case <-time.After(5 * time.Second):
			h.t.Fatal("feed did not stop")
			return nil
		}
	}
}

func (h *harness) gaps() map[string][]coverage.KnownGap {
	h.t.Helper()
	g, err := coverage.OpenGaps(h.t.Context(), h.store.Reader(), team)
	require.NoError(h.t, err)
	return g
}

func (h *harness) push(ev map[string]any) {
	h.t.Helper()
	require.NoError(h.t, h.sock.Push(h.t.Context(), ev))
}

func (h *harness) eventually(cond func() bool) {
	h.t.Helper()
	require.Eventually(h.t, func() bool { h.mu.Lock(); defer h.mu.Unlock(); return cond() }, 5*time.Second, 5*time.Millisecond)
}

func (h *harness) waitLive(n int) {
	h.t.Helper()
	require.NoError(h.t, h.sock.WaitConnected(h.t.Context(), n))
	h.eventually(func() bool { return h.feed.Status().State == Live })
}

func TestStartOpensGapBeforeConnecting(t *testing.T) {
	h := newHarness(t)
	h.channel("C1", true)
	h.channel("C2", false)
	stop := h.start()
	defer func() { require.NoError(t, stop()) }()
	h.waitLive(1)

	g := h.gaps()
	require.Len(t, g["C1"], 1, "member conversation gets a startup gap")
	assert.Equal(t, coverage.ReasonDisconnect, g["C1"][0].Reason)
	assert.Equal(t, top, g["C1"][0].From, "gap starts at coverage's newest end")
	assert.Empty(t, g["C2"], "unjoined channel gets none")
	row, _, err := coverage.Get(t.Context(), h.store.Reader(), team, "C1")
	require.NoError(t, err)
	assert.Equal(t, coverage.Gap, row.State)
	h.eventually(func() bool { return len(h.lives) == 2 && !h.lives[0] && h.lives[1] })
}

func TestEventAppliedAndDropOpensGapFromLiveCheckpoint(t *testing.T) {
	h := newHarness(t)
	h.channel("C1", true)
	stop := h.start()
	defer func() { require.NoError(t, stop()) }()
	h.waitLive(1)

	h.push(map[string]any{"type": "message", "channel": "C1", "ts": "1700000100.000001", "user": "U1", "text": "hi"})
	h.eventually(func() bool { return len(h.published) == 1 })
	m, err := h.store.Message(t.Context(), team, "C1", "1700000100.000001")
	require.NoError(t, err)
	assert.Equal(t, "hi", m.Text)
	assert.Equal(t, apply.KindMessage, h.published[0].Kind)
	assert.Equal(t, "live", h.published[0].Login)

	h.sock.Drop()
	h.waitLive(2)
	g := h.gaps()["C1"]
	require.Len(t, g, 2, "startup gap plus the drop's gap")
	assert.Equal(t, "1700000100.000001", g[1].From, "drop gap starts at the newest applied message")
	assert.Equal(t, Live, h.feed.Status().State)
}

func TestMessageSubtypesMapToTheirKinds(t *testing.T) {
	for sub, want := range map[string]string{
		"message_changed": apply.KindMessageChanged, "message_deleted": apply.KindMessageDeleted,
		"message_replied": apply.KindMessageReplied, "thread_broadcast": apply.KindMessage, "": apply.KindMessage,
	} {
		assert.Equal(t, want, event(slackws.Frame{Type: "message", Subtype: sub}).Kind, sub)
	}
	assert.Equal(t, "reaction_added", event(slackws.Frame{Type: "reaction_added"}).Kind)
}

func TestUnhandledCountedFailedApplyGapsUnknownReported(t *testing.T) {
	h := newHarness(t)
	h.channel("C1", true)
	stop := h.start()
	defer func() { require.NoError(t, stop()) }()
	h.waitLive(1)

	h.push(map[string]any{"type": "user_typing", "channel": "C1"})
	h.push(map[string]any{"type": "user_typing", "channel": "C1"})
	h.push(map[string]any{"type": "reaction_added", "user": "U1", "reaction": 5, "item": map[string]any{"type": "message", "channel": "C1", "ts": "1700000050.000001"}})
	h.push(map[string]any{"type": "message", "channel": "C9", "ts": "1700000100.000001", "user": "U1", "text": "x"})
	h.eventually(func() bool { return len(h.unknown) == 1 })

	assert.Equal(t, []string{"C9"}, h.unknown)
	assert.Equal(t, 2, h.feed.Status().Unhandled["user_typing"])
	var failed []coverage.KnownGap
	for _, g := range h.gaps()["C1"] {
		if g.Reason == coverage.ReasonApplyFailed {
			failed = append(failed, g)
		}
	}
	require.Len(t, failed, 1)
	assert.Equal(t, "1700000050.000001", failed[0].From)
	assert.Equal(t, Live, h.feed.Status().State, "a failed event does not end the feed")
}

func TestReplacedSessionEndsFeed(t *testing.T) {
	h := newHarness(t)
	h.channel("C1", true)
	require.NoError(t, h.store.Bind(t.Context(), store.Binding{TeamID: team, Host: "live.slack.com", Login: "live", UserID: self, Generation: 2}))
	err := h.feed.Run(t.Context())
	require.ErrorIs(t, err, store.ErrStaleGeneration)
}

func TestWhereNamesConversationAndMessage(t *testing.T) {
	for raw, want := range map[string][2]string{
		`{"channel":"C1","ts":"1.1"}`:                        {"C1", "1.1"},
		`{"channel":"C1","deleted_ts":"1.2","ts":"9.9"}`:     {"C1", "1.2"},
		`{"channel":"C1","message":{"ts":"1.3"},"ts":"9.9"}`: {"C1", "1.3"},
		`{"item":{"channel":"C2","ts":"1.4"}}`:               {"C2", "1.4"},
		`{"channel":{"id":"C3","name":"x"}}`:                 {"C3", ""},
		`not json`:                                           {"", ""},
	} {
		c, ts := where([]byte(raw))
		assert.Equal(t, want, [2]string{c, ts}, raw)
	}
}
