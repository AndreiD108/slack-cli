package slackapi

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const (
	testXOXC = "xoxc-1111-2222-3333-secretpart"
	testXOXD = "xoxd-AbC/dEf+GhI=" // decoded; needs encoding in the cookie
)

type staticCreds struct{ s Session }

func (c staticCreds) Session(context.Context) (Session, error) { return c.s, nil }

func testSession() Session {
	return Session{Workspace: "acme.slack.com", XOXC: testXOXC, XOXD: testXOXD, Generation: 7}
}

// fakeClock is a manual clock. In auto mode After advances time at once,
// which suits single-goroutine retry tests; otherwise Advance fires timers.
type fakeClock struct {
	mu     sync.Mutex
	now    time.Time
	auto   bool
	slept  []time.Duration
	timers []fakeTimer
}

type fakeTimer struct {
	at time.Time
	ch chan time.Time
}

func newFakeClock(auto bool) *fakeClock {
	return &fakeClock{now: time.Unix(1_700_000_000, 0), auto: auto}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) After(d time.Duration) <-chan time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	ch := make(chan time.Time, 1)
	c.slept = append(c.slept, d)
	if c.auto {
		c.now = c.now.Add(d)
		ch <- c.now
		return ch
	}
	c.timers = append(c.timers, fakeTimer{at: c.now.Add(d), ch: ch})
	return ch
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
	kept := c.timers[:0]
	for _, t := range c.timers {
		if t.at.After(c.now) {
			kept = append(kept, t)
			continue
		}
		t.ch <- c.now
	}
	c.timers = kept
}

func (c *fakeClock) pending() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.timers)
}

func (c *fakeClock) sleeps() []time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]time.Duration(nil), c.slept...)
}

// step is one scripted transport outcome.
type step struct {
	status     int
	body       string
	header     http.Header
	err        error
	bodyReader io.Reader // replaces body when set
	noWrite    bool      // fail before request headers go out
	before     func()    // runs inside RoundTrip, e.g. to cancel the caller
}

// script is a RoundTripper that replays steps and records requests.
type script struct {
	mu    sync.Mutex
	steps []step
	reqs  []*http.Request
	forms []url.Values
}

func (s *script) RoundTrip(req *http.Request) (*http.Response, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	body, _ := io.ReadAll(req.Body)
	form, _ := url.ParseQuery(string(body))
	s.reqs = append(s.reqs, req)
	s.forms = append(s.forms, form)
	if len(s.steps) == 0 {
		panic("script: no step left for " + req.URL.Path)
	}
	st := s.steps[0]
	s.steps = s.steps[1:]
	if st.before != nil {
		st.before()
	}
	if !st.noWrite {
		if trace := httptrace.ContextClientTrace(req.Context()); trace != nil && trace.WroteHeaders != nil {
			trace.WroteHeaders()
		}
	}
	if st.err != nil {
		return nil, st.err
	}
	var respBody io.Reader = bytes.NewBufferString(st.body)
	if st.bodyReader != nil {
		respBody = st.bodyReader
	}
	h := st.header
	if h == nil {
		h = http.Header{}
	}
	return &http.Response{
		StatusCode: st.status,
		Header:     h,
		Body:       io.NopCloser(respBody),
		Request:    req,
	}, nil
}

func (s *script) calls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.reqs)
}

func reply(body string) step { return step{status: http.StatusOK, body: body} }

// newTestClient wires a client to a script and an auto fake clock.
func newTestClient(t *testing.T, sc *script, mod func(*Options)) (*Client, *fakeClock, *bytes.Buffer) {
	t.Helper()
	clock := newFakeClock(true)
	var logs bytes.Buffer
	opts := Options{
		Credentials: staticCreds{testSession()},
		HTTPClient:  &http.Client{Transport: sc},
		Clock:       clock,
		Jitter:      func(d time.Duration) time.Duration { return d },
		Logger:      slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
	}
	if mod != nil {
		mod(&opts)
	}
	c := New(opts)
	require.NotNil(t, c)
	return c, clock, &logs
}
