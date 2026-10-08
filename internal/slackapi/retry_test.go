package slackapi

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var errReset = &url.Error{Op: "Post", URL: "https://acme.slack.com/api/x", Err: syscall.ECONNRESET}

func retryAfter(v string) http.Header { return http.Header{"Retry-After": {v}} }

func TestReadRetriesServerErrorsWithBackoff(t *testing.T) {
	sc := &script{steps: []step{{status: 503}, {status: 500}, reply(`{"ok":true}`)}}
	c, clock, _ := newTestClient(t, sc, nil)
	_, err := c.Call(t.Context(), "users.list", Read, nil)
	require.NoError(t, err)
	assert.Equal(t, 3, sc.calls())
	assert.Subset(t, clock.sleeps(), []time.Duration{time.Second, 2 * time.Second})
}

func TestReadRetriesConnectionErrors(t *testing.T) {
	sc := &script{steps: []step{{err: errReset}, reply(`{"ok":true}`)}}
	c, _, _ := newTestClient(t, sc, nil)
	_, err := c.Call(t.Context(), "users.list", Read, nil)
	require.NoError(t, err)
	assert.Equal(t, 2, sc.calls())
}

func TestReadGivesUpAfterMaxAttempts(t *testing.T) {
	sc := &script{steps: []step{{status: 502}, {status: 502}, {status: 502}, {status: 502}}}
	c, _, _ := newTestClient(t, sc, nil)
	_, err := c.Call(t.Context(), "users.list", Read, nil)
	te, ok := errors.AsType[*TransportError](err)
	require.True(t, ok, "got %v", err)
	assert.Equal(t, 502, te.Status)
	assert.Equal(t, 4, sc.calls())
}

func TestRead429PushesSharedClockThenRetries(t *testing.T) {
	sc := &script{steps: []step{{status: 429, header: retryAfter("7")}, reply(`{"ok":true}`)}}
	c, clock, logs := newTestClient(t, sc, nil)
	start := clock.Now()
	_, err := c.Call(t.Context(), "conversations.history", Read, nil)
	require.NoError(t, err)
	assert.Equal(t, 2, sc.calls())
	assert.False(t, clock.Now().Before(start.Add(7*time.Second)), "retry must wait out Retry-After")
	assert.Contains(t, logs.String(), "slack rate limited")
}

func TestRead429WithoutRetryAfterUsesDefault(t *testing.T) {
	sc := &script{steps: []step{{status: 429}, reply(`{"ok":true}`)}}
	c, clock, _ := newTestClient(t, sc, nil)
	start := clock.Now()
	_, err := c.Call(t.Context(), "users.list", Read, nil)
	require.NoError(t, err)
	assert.Equal(t, start.Add(defaultRetryAfter), clock.Now())
}

func TestRead429BeyondBudgetReturnsRateLimited(t *testing.T) {
	sc := &script{steps: []step{{status: 429, header: retryAfter("600")}}}
	c, clock, _ := newTestClient(t, sc, nil)
	start := clock.Now()
	_, err := c.Call(t.Context(), "users.list", Read, nil)
	rl, ok := errors.AsType[*RateLimitedError](err)
	require.True(t, ok, "got %v", err)
	assert.Equal(t, 600*time.Second, rl.RetryAfter)
	assert.Equal(t, 1, sc.calls())

	sc.steps = []step{reply(`{"ok":true}`)}
	_, err = c.Call(t.Context(), "users.list", Read, nil)
	require.NoError(t, err)
	assert.False(t, clock.Now().Before(start.Add(600*time.Second)), "the push still holds every later caller")
}

func TestReadRatelimitedBodyIsTreatedAs429(t *testing.T) {
	sc := &script{steps: []step{reply(`{"ok":false,"error":"ratelimited"}`), reply(`{"ok":true}`)}}
	c, _, _ := newTestClient(t, sc, nil)
	_, err := c.Call(t.Context(), "users.list", Read, nil)
	require.NoError(t, err)
	assert.Equal(t, 2, sc.calls())
}

func TestReadCancelDuringBackoff(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	sc := &script{steps: []step{{status: 503, before: cancel}}}
	c, _, _ := newTestClient(t, sc, nil)
	_, err := c.Call(ctx, "users.list", Read, nil)
	require.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, 1, sc.calls())
}

func TestUnexpectedStatusIsNotRetried(t *testing.T) {
	sc := &script{steps: []step{{status: 404, body: "<html>nope</html>"}}}
	c, _, _ := newTestClient(t, sc, nil)
	_, err := c.Call(t.Context(), "users.list", Read, nil)
	te, ok := errors.AsType[*TransportError](err)
	require.True(t, ok, "got %v", err)
	assert.Equal(t, 404, te.Status)
	assert.Equal(t, 1, sc.calls())
}

func TestMutationNeverRetries(t *testing.T) {
	cases := map[string]struct {
		step      step
		ambiguous bool
	}{
		"server error":            {step: step{status: 503}, ambiguous: true},
		"reset after write":       {step: step{err: errReset}, ambiguous: true},
		"failed before any write": {step: step{err: errReset, noWrite: true}},
		"rate limited":            {step: step{status: 429, header: retryAfter("3")}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			sc := &script{steps: []step{tc.step}}
			c, _, _ := newTestClient(t, sc, nil)
			_, err := c.Call(t.Context(), "chat.postMessage", Mutation, url.Values{"text": {"hi"}})
			require.Error(t, err)
			assert.Equal(t, 1, sc.calls())
			_, isAmbiguous := errors.AsType[*AmbiguousError](err)
			assert.Equal(t, tc.ambiguous, isAmbiguous, "got %v", err)
		})
	}
}

func TestMutation429PushesSharedClock(t *testing.T) {
	sc := &script{steps: []step{{status: 429, header: retryAfter("9")}}}
	c, clock, _ := newTestClient(t, sc, nil)
	start := clock.Now()
	_, err := c.Call(t.Context(), "chat.postMessage", Mutation, nil)
	_, limited := errors.AsType[*RateLimitedError](err)
	require.True(t, limited, "got %v", err)

	sc.steps = []step{reply(`{"ok":true}`)}
	_, err = c.Call(t.Context(), "users.list", Read, nil)
	require.NoError(t, err)
	assert.False(t, clock.Now().Before(start.Add(9*time.Second)))
}

func TestMutationCanceledAfterWriteIsAmbiguous(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	sc := &script{steps: []step{{err: context.Canceled, before: cancel}}}
	c, _, _ := newTestClient(t, sc, nil)
	_, err := c.Call(ctx, "chat.postMessage", Mutation, nil)
	_, ambiguous := errors.AsType[*AmbiguousError](err)
	assert.True(t, ambiguous, "got %v", err)
	assert.ErrorIs(t, err, context.Canceled)
}

func TestParseRetryAfter(t *testing.T) {
	now := time.Date(2026, 10, 9, 12, 0, 0, 0, time.UTC)
	cases := map[string]struct {
		in   string
		want time.Duration
		ok   bool
	}{
		"seconds":    {"30", 30 * time.Second, true},
		"padded":     {" 2 ", 2 * time.Second, true},
		"http date":  {now.Add(90 * time.Second).Format(http.TimeFormat), 90 * time.Second, true},
		"past date":  {now.Add(-time.Minute).Format(http.TimeFormat), 0, true},
		"empty":      {"", 0, false},
		"negative":   {"-1", 0, false},
		"garbage":    {"soon", 0, false},
		"over a day": {"999999999", 0, false},
		"fractional": {"1.5", 0, false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got, ok := parseRetryAfter(tc.in, now)
			assert.Equal(t, tc.ok, ok)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestParamsCarryingTokenPanics(t *testing.T) {
	c, _, _ := newTestClient(t, &script{}, nil)
	assert.Panics(t, func() {
		_, _ = c.Call(t.Context(), "users.list", Read, url.Values{"token": {"x"}})
	})
}
