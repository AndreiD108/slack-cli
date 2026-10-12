package sync

import (
	"context"
	"fmt"
	"log/slog"
	"net/url"
	stdsync "sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	authreg "github.com/AndreiD108/slack-cli/internal/auth"
	"github.com/AndreiD108/slack-cli/internal/coverage"
	"github.com/AndreiD108/slack-cli/internal/fakeslack"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
	"github.com/AndreiD108/slack-cli/internal/store"
)

const (
	testTeam = "T0SIM"
	testUser = "U0SELF"
	testXOXC = "xoxc-sim"
	testXOXD = "xoxd-sim"
)

type testLogin struct {
	client     *slackapi.Client
	generation uint64
	rescan     time.Duration
	historyMu  stdsync.Mutex // guards history against setHistory while a syncer runs
	history    authreg.History
}

func (l *testLogin) Name() string             { return "sim" }
func (l *testLogin) Workspace() string        { return "sim.slack.com" }
func (l *testLogin) TeamID() string           { return testTeam }
func (l *testLogin) UserID() string           { return testUser }
func (l *testLogin) Client() *slackapi.Client { return l.client }
func (l *testLogin) UnjoinedRescan() time.Duration {
	if l.rescan == 0 {
		return 24 * time.Hour
	}
	return l.rescan
}

func (l *testLogin) History() authreg.History {
	l.historyMu.Lock()
	defer l.historyMu.Unlock()
	return l.history
}

// setFloor gives every conversation floor: an anchor with no days.
func (l *testLogin) setFloor(floor time.Time) {
	l.setHistory(authreg.History{AnchorAt: floor})
}

func (l *testLogin) setHistory(h authreg.History) {
	l.historyMu.Lock()
	defer l.historyMu.Unlock()
	l.history = h
}

func (l *testLogin) Scope() store.Scope {
	return store.Scope{TeamID: testTeam, Generation: l.generation}
}

type creds struct{}

func (creds) Session(context.Context) (slackapi.Session, error) {
	return slackapi.Session{Workspace: "sim.slack.com", XOXC: testXOXC, XOXD: testXOXD, Generation: 1}, nil
}

// env is a synthetic workspace behind fakeslack and a bound temp store.
type env struct {
	t     *testing.T
	now   time.Time
	ws    *fakeslack.Workspace
	srv   *fakeslack.Server
	store *store.Store
	login *testLogin
}

func newEnv(t *testing.T) *env {
	t.Helper()
	ws := fakeslack.NewWorkspace(testTeam, testUser)
	ws.Plan = "std"
	srv := fakeslack.New(testXOXC, testXOXD)
	t.Cleanup(srv.Close)
	srv.ServeWorkspace(ws)
	return &env{t: t, now: time.Now(), ws: ws, srv: srv, store: openStore(t, t.TempDir()), login: newLogin(srv.URL, time.Millisecond)}
}

func newLogin(baseURL string, interval time.Duration) *testLogin {
	return &testLogin{client: slackapi.New(slackapi.Options{Credentials: creds{}, BaseURL: baseURL, Interval: interval}), generation: 1}
}

func openStore(t *testing.T, dir string) *store.Store {
	t.Helper()
	st, err := store.Open(t.Context(), store.Options{Dir: dir})
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	require.NoError(t, st.Bind(t.Context(), store.Binding{
		TeamID: testTeam, Host: "sim.slack.com", Login: "sim", UserID: testUser, Generation: 1,
	}))
	return st
}

func (e *env) crawl(workers int) *crawl {
	return newCrawl(e.login, e.store, slog.New(slog.DiscardHandler), time.Now, workers, nil)
}

// run crawls until no unit is left.
func (e *env) run(workers int) *crawl {
	e.t.Helper()
	c := e.crawl(workers)
	runSched(e.t, c.sched, idle(c.sched))
	return c
}

// ago is a Slack timestamp d before the env's start, unique by seq.
func (e *env) ago(d time.Duration, seq int) string {
	return fmt.Sprintf("%d.%06d", e.now.Add(-d).Unix(), seq)
}

// days is a duration of n days.
func days(n int) time.Duration { return time.Duration(n) * 24 * time.Hour }

// postSpread posts n messages by user, evenly from back to until before the
// env's start, and returns their timestamps oldest first.
func (e *env) postSpread(conv, user string, n int, back, until time.Duration) []string {
	out := make([]string, n)
	for i := range n {
		at := e.now.Add(-back + (back-until)/time.Duration(n)*time.Duration(i))
		ts := fmt.Sprintf("%d.%06d", at.Unix(), i)
		e.ws.Post(conv, fakeslack.SimMessage{TS: ts, User: user, Text: "m"})
		out[i] = ts
	}
	return out
}

func (e *env) coverage(conv string) coverage.Row {
	e.t.Helper()
	row, ok, err := coverage.Get(e.t.Context(), e.store.Reader(), testTeam, conv)
	require.NoError(e.t, err)
	require.True(e.t, ok, "coverage row of %s", conv)
	return row
}

func (e *env) count(query string, args ...any) int {
	e.t.Helper()
	var n int
	require.NoError(e.t, e.store.Reader().QueryRowContext(e.t.Context(), query, args...).Scan(&n))
	return n
}

func (e *env) messages(conv string) int {
	return e.count("SELECT COUNT(*) FROM messages WHERE team_id = ? AND conversation_id = ?", testTeam, conv)
}

// historyCalls lists conversations.history requests for conv.
func (e *env) historyCalls(conv string) []url.Values {
	var out []url.Values
	for _, r := range e.srv.RequestsFor("conversations.history") {
		if conv == "" || r.Form.Get("channel") == conv {
			out = append(out, r.Form)
		}
	}
	return out
}

// floor is the member conversations' floor.
func (l *testLogin) floor() time.Time { return l.History().Floor(false) }

// floorAt is history settings whose every floor is the Slack timestamp ts;
// "" for none.
func floorAt(ts string) authreg.History {
	if ts == "" {
		return authreg.History{}
	}
	return authreg.History{AnchorAt: time.Unix(tsSeconds(ts), 0)}
}
