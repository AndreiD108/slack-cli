//go:build integration

package slackapi_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/fakeslack"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
)

const (
	xoxc = "xoxc-0000-1111-2222-fixture"
	xoxd = "xoxd-Fix/ture+Value=="
	pace = 40 * time.Millisecond
)

type creds struct{ s slackapi.Session }

func (c creds) Session(context.Context) (slackapi.Session, error) { return c.s, nil }

func setup(t *testing.T, session slackapi.Session) (*fakeslack.Server, *slackapi.Client, *bytes.Buffer) {
	t.Helper()
	srv := fakeslack.New(xoxc, xoxd)
	t.Cleanup(srv.Close)
	srv.ServeFixtures()
	var logs bytes.Buffer
	c := slackapi.New(slackapi.Options{
		Credentials: creds{session},
		BaseURL:     srv.URL,
		Interval:    pace,
		Jitter:      func(time.Duration) time.Duration { return 10 * time.Millisecond },
		Logger:      slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
	})
	return srv, c, &logs
}

func goodSession() slackapi.Session {
	return slackapi.Session{Workspace: "acme-fixture.slack.com", XOXC: xoxc, XOXD: xoxd, Generation: 3}
}

func TestWrappersAgainstFixtures(t *testing.T) {
	srv, c, logs := setup(t, goodSession())
	ctx := t.Context()

	at, err := c.AuthTest(ctx)
	require.NoError(t, err)
	assert.Equal(t, "U0000000001", at.UserID)
	assert.Equal(t, "T0000000001", at.TeamID)

	boot, err := c.UserBoot(ctx)
	require.NoError(t, err)
	assert.Equal(t, "U0000000001", boot.Self.ID)
	assert.Equal(t, "acme-fixture", boot.Team.Domain)
	require.Len(t, boot.Channels, 1)
	assert.True(t, boot.Channels[0].IsGeneral)
	require.Len(t, boot.IMs, 1)
	assert.Equal(t, "U0000000002", boot.IMs[0].User)
	assert.Contains(t, string(boot.Raw), `"cache_version"`)

	counts, err := c.Counts(ctx)
	require.NoError(t, err)
	require.Len(t, counts.Channels, 2)
	assert.Equal(t, 1, counts.Channels[0].MentionCount)
	assert.Equal(t, "1790000200.000300", counts.Channels[0].Latest)

	convs, err := c.ConversationsList(ctx, slackapi.ConversationsParams{Types: []string{"public_channel", "im"}})
	require.NoError(t, err)
	require.Len(t, convs.Conversations, 3)
	assert.Contains(t, string(convs.Conversations[0].Raw), `"purpose"`)

	var ts []string
	for page, err := range c.HistoryPages(ctx, slackapi.HistoryParams{Channel: "C0000000001"}) {
		require.NoError(t, err)
		for _, m := range page.Messages {
			ts = append(ts, m.TS)
		}
	}
	assert.Equal(t, []string{"1790000200.000300", "1790000150.000200", "1790000100.000100"}, ts)

	replies, err := c.Replies(ctx, slackapi.HistoryParams{Channel: "C0000000001", TS: "1790000150.000200"})
	require.NoError(t, err)
	require.Len(t, replies.Messages, 2)
	assert.Equal(t, "1790000150.000200", replies.Messages[1].ThreadTS)

	var users []string
	for page, err := range c.UsersListPages(ctx, 0, "") {
		require.NoError(t, err)
		for _, u := range page.Members {
			users = append(users, u.ID)
		}
	}
	assert.Equal(t, []string{"U0000000001", "U0000000002", "USLACKBOT"}, users)

	u, err := c.UsersInfo(ctx, "U0000000002")
	require.NoError(t, err)
	assert.Equal(t, "bob", u.Profile.DisplayName)

	for _, r := range srv.Requests() {
		assert.Equal(t, xoxc, r.Form.Get("token"), r.Method)
		assert.Equal(t, "d="+url.QueryEscape(xoxd), r.Cookie, r.Method)
	}
	for _, r := range append(srv.RequestsFor("conversations.history"), srv.RequestsFor("conversations.replies")...) {
		assert.Equal(t, "999", r.Form.Get("limit"))
	}
	for _, secret := range []string{xoxc, "xoxd-", "Synthetic", "files-pri"} {
		assert.NotContains(t, logs.String(), secret)
	}
}

func TestWrongCredentialsAreSessionInvalid(t *testing.T) {
	bad := goodSession()
	bad.XOXD = "xoxd-other"
	srv, c, _ := setup(t, bad)
	_, err := c.AuthTest(t.Context())
	require.ErrorIs(t, err, slackapi.ErrSessionInvalid)
	assert.Len(t, srv.Requests(), 1)
}

func TestInjectedInvalidAuth(t *testing.T) {
	srv, c, _ := setup(t, goodSession())
	srv.Inject("users.info", fakeslack.SlackError("invalid_auth"))
	_, err := c.UsersInfo(t.Context(), "U0000000002")
	sie, ok := errors.AsType[*slackapi.SessionInvalidError](err)
	require.True(t, ok, "got %v", err)
	assert.Equal(t, uint64(3), sie.Generation)
}

func TestRateLimitBacksOffEveryGoroutine(t *testing.T) {
	srv, c, _ := setup(t, goodSession())
	srv.Inject("users.info", fakeslack.RateLimit("1"))

	var wg sync.WaitGroup
	errs := make(chan error, 5)
	start := time.Now()
	for i := range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if i > 0 {
				time.Sleep(5 * time.Millisecond) // the 429 call goes first
			}
			_, err := c.UsersInfo(t.Context(), "U0000000002")
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}

	reqs := srv.Requests()
	require.Len(t, reqs, 6, "five calls plus one retry")
	limitedAt := reqs[0].At
	var after []time.Time
	for _, r := range reqs[1:] {
		after = append(after, r.At)
	}
	sort.Slice(after, func(i, j int) bool { return after[i].Before(after[j]) })
	// Calls admitted before the 429 arrived may already be on the wire; every
	// later start waits out Retry-After.
	pushed := 0
	for _, at := range after {
		if !at.Before(limitedAt.Add(time.Second)) {
			pushed++
		}
	}
	assert.GreaterOrEqual(t, pushed, 4, "the retry and the queued callers all wait for Retry-After")
	for i := 1; i < len(after); i++ {
		assert.GreaterOrEqual(t, after[i].Sub(after[i-1]), pace-5*time.Millisecond, "starts stay paced")
	}
	assert.Less(t, time.Since(start), 5*time.Second)
}

func TestConnectionResetRetriesReads(t *testing.T) {
	srv, c, _ := setup(t, goodSession())
	srv.Inject("users.info", fakeslack.Reset())
	u, err := c.UsersInfo(t.Context(), "U0000000002")
	require.NoError(t, err)
	assert.Equal(t, "U0000000002", u.ID)
	assert.Len(t, srv.RequestsFor("users.info"), 2)
}

func TestServerErrorRetriesReads(t *testing.T) {
	srv, c, _ := setup(t, goodSession())
	srv.Inject("auth.test", fakeslack.Status(http.StatusServiceUnavailable))
	_, err := c.AuthTest(t.Context())
	require.NoError(t, err)
	assert.Len(t, srv.RequestsFor("auth.test"), 2)
}

func TestMutationIsNeverRetried(t *testing.T) {
	cases := map[string]struct {
		fault     fakeslack.Fault
		ambiguous bool
	}{
		"reset":        {fakeslack.Reset(), true},
		"server error": {fakeslack.Status(http.StatusInternalServerError), true},
		"rate limited": {fakeslack.RateLimit("2"), false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			srv, c, _ := setup(t, goodSession())
			srv.Reply("chat.postMessage", []byte(`{"ok":true}`))
			srv.Inject("chat.postMessage", tc.fault)
			_, err := c.Call(t.Context(), "chat.postMessage", slackapi.Mutation, url.Values{"channel": {"C0000000001"}, "text": {"hi"}})
			require.Error(t, err)
			_, ambiguous := errors.AsType[*slackapi.AmbiguousError](err)
			assert.Equal(t, tc.ambiguous, ambiguous, "got %v", err)
			assert.Len(t, srv.RequestsFor("chat.postMessage"), 1)
		})
	}
}

func TestCookieRotationFromServer(t *testing.T) {
	srv, c, _ := setup(t, goodSession())
	srv.Inject("auth.test", fakeslack.SetCookie("d="+url.QueryEscape("xoxd-rotated/1")+"; Path=/; Secure", "d-s=1790000000; Path=/"))
	_, err := c.AuthTest(t.Context())
	require.NoError(t, err)
	assert.Equal(t, int64(1), c.Rotations())
}
