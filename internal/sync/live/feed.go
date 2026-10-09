// Package live is one login's change feed: it keeps the Slack websocket
// open through slackws, applies each event through internal/apply, and
// records a disconnect gap for every member conversation whenever the feed
// is down, including at start.
package live

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	stdsync "sync"
	"time"

	"github.com/AndreiD108/slack-cli/internal/apply"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
	"github.com/AndreiD108/slack-cli/internal/store"
	"github.com/AndreiD108/slack-cli/internal/sync/live/slackws"
)

// Login is the session side of one login: session.Runtime implements it.
type Login interface {
	Name() string
	Workspace() string
	TeamID() string
	UserID() string
	Client() *slackapi.Client
	Scope() store.Scope
}

// State is where the feed's connection is.
type State string

// Feed states.
const (
	Connecting State = "connecting" // no connection has reached hello yet
	Live       State = "live"
	Down       State = "down" // a connection dropped; reconnecting
)

// Options configure a Feed.
type Options struct {
	Store   *store.Store
	Applier *apply.Applier
	Log     *slog.Logger
	Now     func() time.Time
	// OnLive runs when the feed goes live (true) or down (false).
	OnLive func(live bool)
	// OnUnknown receives a conversation an event named that the store does
	// not hold.
	OnUnknown func(conversation string)
	// Refresh receives the kind of an event that failed to apply or asked
	// for a refresh; true when a resource refresh repairs that kind, and then
	// no gap opens.
	Refresh func(kind string) bool
	// Socket overrides connection settings; Endpoint, OnDown, OnLive,
	// OnFrame, and Fatal are the feed's.
	Socket slackws.Options
	// HTTPClient dials the websocket; nil uses slackws's default.
	HTTPClient *http.Client
	// Keep holds the last Keep raw frames for Frames; 0 keeps none. Frames
	// hold message text, so only smoke roots set it.
	Keep int
}

// Status is a snapshot of the feed.
type Status struct {
	State State
	Since time.Time // when State began
	// Unhandled counts frames per type that have no handler.
	Unhandled map[string]int
}

// Feed is one login's websocket feed.
type Feed struct {
	login  Login
	scope  store.Scope // the generation this feed writes under
	opts   Options
	target apply.Target

	drop chan struct{}

	mu        stdsync.Mutex
	state     State
	since     time.Time
	unhandled map[string]int
	frames    []json.RawMessage
}

// New builds a Feed for login under its current credential generation.
func New(login Login, opts Options) *Feed {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.OnLive == nil {
		opts.OnLive = func(bool) {}
	}
	if opts.OnUnknown == nil {
		opts.OnUnknown = func(string) {}
	}
	if opts.Refresh == nil {
		opts.Refresh = func(string) bool { return false }
	}
	scope := login.Scope()
	return &Feed{
		login: login, scope: scope, opts: opts,
		target: apply.Target{
			Login: login.Name(), Workspace: login.Workspace(), TeamID: login.TeamID(),
			UserID: login.UserID(), Scope: scope,
		},
		drop:  make(chan struct{}, 1),
		state: Connecting, since: opts.Now(), unhandled: map[string]int{},
	}
}

// Drop ends a live connection as a network failure would; the feed records
// the gaps and reconnects. Reports false when the feed is not live.
func (f *Feed) Drop() bool {
	if f.Status().State != Live {
		return false
	}
	select {
	case f.drop <- struct{}{}:
	default:
	}
	return true
}

// Run keeps the feed open until ctx ends. It returns early when the login's
// session is rejected or replaced, or when a gap cannot be recorded.
func (f *Feed) Run(ctx context.Context) error {
	o := f.opts.Socket
	o.Endpoint = endpoint{f.login.Client()}
	o.HTTPClient = f.opts.HTTPClient
	o.Log = f.opts.Log
	o.OnDown = f.down
	o.OnLive = f.live
	o.OnFrame = f.frame
	o.Fatal = fatal
	o.Drop = f.drop
	return slackws.Run(ctx, o)
}

// Frames returns the raw frames kept under Options.Keep, oldest first.
func (f *Feed) Frames() []json.RawMessage {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.frames)
}

func (f *Feed) keep(raw json.RawMessage) {
	if f.opts.Keep <= 0 {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.frames) == f.opts.Keep {
		f.frames = slices.Delete(f.frames, 0, 1)
	}
	f.frames = append(f.frames, slices.Clone(raw))
}

// Status reports the feed's state.
func (f *Feed) Status() Status {
	f.mu.Lock()
	defer f.mu.Unlock()
	counts := make(map[string]int, len(f.unhandled))
	for k, v := range f.unhandled {
		counts[k] = v
	}
	return Status{State: f.state, Since: f.since, Unhandled: counts}
}

func fatal(err error) bool {
	return errors.Is(err, slackapi.ErrSessionInvalid) || errors.Is(err, store.ErrStaleGeneration)
}

func (f *Feed) setState(s State) {
	f.mu.Lock()
	f.state, f.since = s, f.opts.Now()
	f.mu.Unlock()
}

// down records the gaps before any reconnect, so no event can be missed
// without one.
func (f *Feed) down(ctx context.Context, cause error) error {
	f.mu.Lock()
	wasLive := f.state == Live
	f.mu.Unlock()
	if wasLive {
		f.setState(Down)
	}
	f.opts.OnLive(false)
	n, err := OpenDisconnectGaps(ctx, f.opts.Store, f.scope)
	if err != nil {
		return err
	}
	f.opts.Log.Debug("feed down; gaps opened", "gaps", n, "cause", cause)
	return nil
}

func (f *Feed) live(context.Context) {
	f.setState(Live)
	f.opts.OnLive(true)
}

// frame applies one event. A frame with no handler is counted; one that
// fails to apply opens a gap on its conversation or queues a refresh of its
// resource, and the feed goes on.
func (f *Feed) frame(ctx context.Context, fr slackws.Frame) error {
	f.keep(fr.Raw)
	ev := event(fr)
	if !f.opts.Applier.Handles(ev.Kind) {
		f.mu.Lock()
		f.unhandled[ev.Kind]++
		first := f.unhandled[ev.Kind] == 1
		f.mu.Unlock()
		if first {
			f.opts.Log.Debug("feed event type not applied", "type", ev.Kind)
		}
		return nil
	}
	res, err := f.opts.Applier.Apply(ctx, f.target, ev)
	switch {
	case errors.Is(err, store.ErrStaleGeneration), ctx.Err() != nil:
		return err
	case err != nil && f.opts.Refresh(ev.Kind):
		f.opts.Log.Warn("feed event not applied; resource refresh queued", "type", ev.Kind, "err", err)
		return nil
	case err != nil:
		conv, ts := where(fr.Raw)
		f.opts.Log.Warn("feed event not applied; gap opened", "type", ev.Kind, "conversation", conv, "err", err)
		if conv == "" {
			return nil
		}
		if gerr := openApplyGap(ctx, f.opts.Store, f.scope, conv, ts); gerr != nil {
			if errors.Is(gerr, store.ErrStaleGeneration) {
				return gerr
			}
			f.opts.Log.Warn("feed gap not recorded", "conversation", conv, "err", gerr)
		}
		return nil
	}
	if res.Unknown != "" {
		f.opts.OnUnknown(res.Unknown)
	}
	if res.Refresh {
		f.opts.Refresh(ev.Kind)
	}
	return nil
}

// endpoint dials the login's websocket through its Slack client.
type endpoint struct{ c *slackapi.Client }

func (e endpoint) Fresh(ctx context.Context) (string, http.Header, error) {
	return e.c.WebSocketDial(ctx)
}

func (e endpoint) Reconnect(ctx context.Context, raw string) (string, http.Header, error) {
	return e.c.WebSocketHandshake(ctx, raw, nil)
}
