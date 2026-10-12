package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/AndreiD108/slack-cli/internal/bus"
	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/reads"
	"github.com/AndreiD108/slack-cli/internal/session"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// WatchQueue is how many events wait for one slow watcher before it drops.
const WatchQueue = 1000

// Watch streams a login's applied changes. Each watcher holds its own
// bounded queue on the bus, so a slow one never delays ingestion.
type Watch struct {
	// Route resolves the request's login; session.Manager.Route.
	Route func(func(http.ResponseWriter, *http.Request, *session.Runtime)) http.Handler
	Bus   *bus.Bus
	Reads *reads.Reader
	Scope func(*session.Runtime) reads.Scope
	// Login looks a login up again after its feed stops; session.Manager.Login.
	Login func(name string) (*session.Runtime, error)
	// QueueSize defaults to WatchQueue.
	QueueSize int
	Now       func() time.Time
}

// Routes registers the watch stream on mux.
func (h *Watch) Routes(mux *http.ServeMux) {
	mux.Handle("GET "+wire.PathWatch, Streaming(h.Route(h.serve)))
}

func (h *Watch) serve(w http.ResponseWriter, r *http.Request, rt *session.Runtime) {
	f, filter, err := h.filter(r, rt)
	if err != nil {
		wire.WriteError(w, err)
		return
	}
	size, now := h.QueueSize, h.Now
	if size <= 0 {
		size = WatchQueue
	}
	if now == nil {
		now = time.Now
	}
	q := bus.NewQueue(size, now)
	cancel := h.Bus.Subscribe(func(e bus.Event) {
		if f.Match(e) {
			q.Push(e)
		}
	})
	defer cancel()
	// A feed that stopped before the subscription is checked once here.
	q.Push(bus.Event{Kind: bus.KindFeedStopped})

	ctx := r.Context()
	sw := NDJSON(w)
	if sw.Write(wire.WatchSubscribed, wire.WatchSubscribedRecord{
		Login: rt.Name(), Workspace: rt.Workspace(), TeamID: rt.TeamID(),
		FeedLive: h.Scope(rt).FeedLive, Filter: filter,
	}) != nil {
		return
	}
	for {
		it, err := q.Next(ctx)
		if err != nil {
			switch {
			case ShuttingDown(ctx):
				_ = sw.Write(wire.WatchClosed, wire.WatchEndRecord{
					Reason: wire.ClosedDaemonStopped, Login: rt.Name(), Message: "the daemon is stopping",
					NextStep: "rerun `slack-cli watch` once the daemon runs again; read history for the time between",
				})
			case Purged(ctx):
				_ = sw.Write(wire.WatchClosed, wire.WatchEndRecord{
					Reason: wire.ClosedArchivePurge, Login: rt.Name(), Message: "archive purge in progress",
					NextStep: "rerun `slack-cli watch` in 30 seconds; read history for the time between",
				})
			}
			return
		}
		if it.Event != nil {
			rec, err := h.event(ctx, rt, *it.Event)
			if err != nil || sw.Write(wire.WatchEvent, rec) != nil {
				return
			}
			continue
		}
		if g := it.Gap; g.Dropped > 0 || g.Disconnected {
			rec := wire.WatchGapRecord{
				Reason: wire.GapOverflow, Dropped: g.Dropped, FromTS: g.FromTS, ToTS: g.ToTS,
				At: g.At.UTC().Format(time.RFC3339Nano),
			}
			if g.Disconnected {
				rec.Reason = wire.GapFeedDisconnected
			}
			if sw.Write(wire.WatchGap, rec) != nil {
				return
			}
		}
		if it.Gap.Stopped {
			if kind, end := h.ended(rt); kind != "" {
				_ = sw.Write(kind, end)
				return
			}
		}
	}
}

// event renders one bus event: a change about a message carries the stored
// message as reads render it (compact); a membership or users change names
// the member. The event's payload never leaves the daemon.
func (h *Watch) event(ctx context.Context, rt *session.Runtime, e bus.Event) (wire.WatchEventRecord, error) {
	rec := wire.WatchEventRecord{Type: e.Kind, Group: bus.Group(e), Conversation: e.Conversation, ThreadTS: e.Thread, TS: e.TS}
	s := h.Scope(rt)
	switch {
	case e.Conversation != "" && e.TS != "":
		m, err := h.Reads.Store.Message(ctx, s.TeamID, e.Conversation, e.TS)
		if errors.Is(err, store.ErrNotFound) {
			return rec, nil
		}
		if err != nil {
			return rec, err
		}
		recs, err := h.Reads.MessageRecords(ctx, s, e.Conversation, []store.Message{m}, false)
		if err != nil {
			return rec, err
		}
		rec.Message = &recs[0]
	case rec.Group == bus.GroupMembership || rec.Group == bus.GroupUsers:
		rec.Member = firstOf(member(e.Payload), rt.UserID())
	}
	return rec, nil
}

// member reads the member an event is about: user as an id, or user.id.
func member(payload json.RawMessage) string {
	var e struct {
		User json.RawMessage `json:"user"`
	}
	if json.Unmarshal(payload, &e) != nil {
		return ""
	}
	var id string
	if json.Unmarshal(e.User, &id) == nil {
		return id
	}
	var u struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(e.User, &u)
	return u.ID
}

func firstOf(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// filter resolves the query against rt's archive. A login without sync has
// no feed, so it is refused rather than left silent.
func (h *Watch) filter(r *http.Request, rt *session.Runtime) (bus.Filter, wire.WatchFilter, error) {
	q, err := wire.ParseWatchQuery(r.URL.Query())
	if err != nil {
		return bus.Filter{}, wire.WatchFilter{}, err
	}
	if !rt.SyncEnabled() {
		return bus.Filter{}, wire.WatchFilter{}, syncOff(rt)
	}
	ctx, s := r.Context(), h.Scope(rt)
	f := bus.Filter{Login: rt.Name(), TeamID: rt.TeamID(), UserID: rt.UserID(), Conversations: map[string]bool{}, Threads: map[bus.Thread]bool{}, Groups: map[string]bool{}}
	out := wire.WatchFilter{Conversations: []wire.WatchConversation{}, Threads: []wire.WatchThread{}, Kinds: q.Kinds}
	for _, name := range q.Conversations {
		c, err := h.Reads.OneConversation(ctx, s, name)
		if err != nil {
			return bus.Filter{}, wire.WatchFilter{}, err
		}
		if !f.Conversations[c.ID] {
			f.Conversations[c.ID] = true
			out.Conversations = append(out.Conversations, wire.WatchConversation{ID: c.ID, Name: c.Name})
		}
	}
	for _, t := range q.Threads {
		c, err := h.Reads.OneConversation(ctx, s, t.Conversation)
		if err != nil {
			return bus.Filter{}, wire.WatchFilter{}, err
		}
		key := bus.Thread{Conversation: c.ID, TS: t.ThreadTS}
		if !f.Threads[key] {
			f.Threads[key] = true
			out.Threads = append(out.Threads, wire.WatchThread{Conversation: c.ID, ThreadTS: t.ThreadTS})
		}
	}
	for _, k := range q.Kinds {
		f.Groups[k] = true
	}
	if len(out.Kinds) == 0 {
		out.Kinds = bus.Groups()
	}
	return f, out, nil
}

// ended decides whether a stopped feed ends the stream: the login expired,
// was removed or replaced, or its sync was turned off. A renewed session
// restarts the feed, so the stream goes on.
func (h *Watch) ended(rt *session.Runtime) (string, wire.WatchEndRecord) {
	end := wire.WatchEndRecord{Login: rt.Name()}
	if err := rt.Expired(); err != nil {
		f := failure.From(err)
		end.Message, end.NextStep = f.Message, f.NextStep
		return wire.WatchLoginExpired, end
	}
	cur, err := h.Login(rt.Name())
	var f *failure.Error
	switch {
	case err != nil && errors.As(err, &f) && f.Class == failure.NotFound:
		end.Reason, end.Message = wire.ClosedLoginRemoved, f.Message
		end.NextStep = "run `slack-cli auth list` to see the logins; watch with one of them"
	case err != nil:
		f = failure.From(err)
		end.Reason, end.Message, end.NextStep = wire.ClosedLoginBlocked, f.Message, f.NextStep
	case cur != rt:
		end.Reason = wire.ClosedLoginReplaced
		end.Message = fmt.Sprintf("login %s now belongs to another team or user", rt.Name())
		end.NextStep = "rerun `slack-cli watch`; conversation ids from before do not apply"
	case !cur.SyncEnabled():
		f = syncOff(rt)
		end.Reason, end.Message, end.NextStep = wire.ClosedSyncDisabled, f.Message, f.NextStep
	default:
		return "", end
	}
	return wire.WatchClosed, end
}

func syncOff(rt *session.Runtime) *failure.Error {
	return failure.New(failure.Conflict,
		fmt.Sprintf("sync is off for login %s, so no live feed applies events to watch", rt.Name()),
		fmt.Sprintf("run `slack-cli sync enable --login %s`, then watch again", rt.Name()))
}
