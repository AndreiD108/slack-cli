package mutate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AndreiD108/slack-cli/internal/store/attempts"

	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/apply"
	"github.com/AndreiD108/slack-cli/internal/bus"
	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/fakeslack"
	"github.com/AndreiD108/slack-cli/internal/personal"
	"github.com/AndreiD108/slack-cli/internal/reads"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
	"github.com/AndreiD108/slack-cli/internal/store"
)

const (
	team = "T0MUT"
	host = "mut.slack.com"
	self = "U0SELF"
	peer = "U0PEER"
	xoxc = "xoxc-1111-2222-3333-mut"
	xoxd = "xoxd-Mut/Cookie=="
)

// creds serves the fixture session at a generation a test may advance, as a
// re-login does.
type creds struct{ gen *atomic.Uint64 }

func (c creds) Session(context.Context) (slackapi.Session, error) {
	return slackapi.Session{XOXC: xoxc, XOXD: xoxd, Generation: c.gen.Load()}, nil
}

// fixture is a Mutator over a bound temp store and a fake workspace holding:
//
//	users    U0SELF self, U0PEER peer, U0THIRD third
//	C1       #general, joined
//	C2       #lobby, not joined
//	P1       #secret, private, joined
//	D1       DM with U0PEER
type fixture struct {
	t     *testing.T
	st    *store.Store
	ws    *fakeslack.Workspace
	srv   *fakeslack.Server
	m     *Mutator
	login Login
	waits int
	gen   atomic.Uint64

	mu     sync.Mutex
	events []bus.Event
	clock  int
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	st, err := store.Open(t.Context(), store.Options{Dir: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	require.NoError(t, st.Bind(t.Context(), store.Binding{TeamID: team, Host: host, Login: "a", UserID: self, Generation: 1}))

	ws := fakeslack.NewWorkspace(team, self)
	srv := fakeslack.New(xoxc, xoxd)
	t.Cleanup(srv.Close)
	srv.ServeWorkspace(ws)
	srv.ServeWrites(ws)
	srv.ServeFiles(ws)
	srv.ServePersonal(ws)
	srv.ServeDrafts(ws)

	f := &fixture{t: t, st: st, ws: ws, srv: srv}
	f.gen.Store(1)
	scope := store.Scope{TeamID: team, Generation: 1}
	require.NoError(t, st.WriteTeam(t.Context(), scope, func(tx *store.TeamTx) error {
		for _, u := range []string{self, peer, "U0THIRD"} {
			if u != self {
				ws.AddUser(u)
			}
			if err := tx.UpsertUser(store.User{ID: u, Name: "name-" + u}); err != nil {
				return err
			}
		}
		for _, c := range []struct {
			sim  fakeslack.SimConversation
			kind store.Kind
		}{
			{fakeslack.SimConversation{ID: "C1", Name: "general", Kind: "channel", Member: true}, store.KindChannel},
			{fakeslack.SimConversation{ID: "C2", Name: "lobby", Kind: "channel"}, store.KindChannel},
			{fakeslack.SimConversation{ID: "P1", Name: "secret", Kind: "private", Member: true}, store.KindPrivate},
			{fakeslack.SimConversation{ID: "D1", Kind: "im", Peer: peer}, store.KindDM},
		} {
			ws.AddConversation(c.sim)
			conv := store.Conversation{ID: c.sim.ID, Kind: c.kind, Name: c.sim.Name, Joined: c.sim.Member || c.kind == store.KindDM}
			if c.kind == store.KindDM {
				conv.DMUserID = peer
			}
			if err := tx.UpsertConversation(conv); err != nil {
				return err
			}
		}
		return nil
	}))

	b := bus.New()
	b.Subscribe(func(e bus.Event) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.events = append(f.events, e)
	})
	handlers := apply.Slack()
	personal.Register(handlers)
	f.m = &Mutator{
		Store: st, Reads: &reads.Reader{Store: st}, Applier: apply.New(st, b, handlers),
		Log:   slog.New(slog.NewTextHandler(io.Discard, nil)),
		Sleep: func(context.Context, time.Duration) { f.waits++ },
	}
	f.login = Login{
		Name: "a", Workspace: host, UserID: self, Scope: scope,
		Reads: reads.Scope{TeamID: team, Workspace: host},
		Slack: slackapi.New(slackapi.Options{Credentials: creds{&f.gen}, BaseURL: srv.URL, Interval: time.Millisecond, MaxAttempts: 1}),
	}
	return f
}

// ts hands out increasing timestamps for seeded messages.
func (f *fixture) ts() string {
	f.clock++
	return fmt.Sprintf("1700000000.%06d", f.clock)
}

// seed posts a message in Slack and, when stored, in the local store too.
func (f *fixture) seed(conv, user, text, parent string, stored bool) string {
	f.t.Helper()
	ts := f.ts()
	m := fakeslack.SimMessage{TS: ts, User: user, Text: text}
	if parent == "" {
		f.ws.Post(conv, m)
	} else {
		f.ws.Reply(conv, parent, m)
	}
	if stored {
		thread := parent
		if thread == "" {
			thread = ts
		}
		require.NoError(f.t, f.st.WriteTeam(f.t.Context(), f.login.Scope, func(tx *store.TeamTx) error {
			_, err := tx.WriteMessage(store.Message{Conversation: conv, TS: ts, ThreadTS: thread, User: user, Text: text}, nil, nil)
			return err
		}))
	}
	return ts
}

func (f *fixture) attempt(id string) attempts.Attempt {
	f.t.Helper()
	a, err := attempts.Get(f.st, f.t.Context(), id)
	require.NoError(f.t, err)
	return a
}

func (f *fixture) message(conv, ts string) (store.Message, bool) {
	f.t.Helper()
	m, err := f.st.Message(f.t.Context(), team, conv, ts)
	if errors.Is(err, store.ErrNotFound) {
		return store.Message{}, false
	}
	require.NoError(f.t, err)
	return m, true
}

func (f *fixture) conversation(id string) store.Conversation {
	f.t.Helper()
	c, err := f.st.Conversation(f.t.Context(), team, id)
	require.NoError(f.t, err)
	return c
}

func (f *fixture) eventKinds() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, len(f.events))
	for i, e := range f.events {
		out[i] = e.Kind
	}
	return out
}

// failed requires err to be a failure and returns it.
func failed(t *testing.T, err error) *failure.Error {
	t.Helper()
	fe, ok := errors.AsType[*failure.Error](err)
	require.True(t, ok, "%v", err)
	return fe
}

// decode requires a mutation to succeed and turns its reply into T:
// decode[T](t)(f.m.Send(...)).
func decode[T any](t *testing.T) func(reply any, err error) T {
	return func(reply any, err error) T {
		t.Helper()
		require.NoError(t, err)
		b, err := json.Marshal(reply)
		require.NoError(t, err)
		var out T
		require.NoError(t, json.Unmarshal(b, &out))
		return out
	}
}
