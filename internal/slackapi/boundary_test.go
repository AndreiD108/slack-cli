package slackapi

import (
	"context"
	"errors"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMutationWithInvalidReplyIsAmbiguous(t *testing.T) {
	for name, body := range map[string]string{"not json": "<html>", "empty object": "{}", "null": "null"} {
		t.Run(name, func(t *testing.T) {
			sc := &script{steps: []step{reply(body)}}
			c, _, _ := newTestClient(t, sc, nil)
			_, err := c.Call(t.Context(), "chat.postMessage", Mutation, nil)
			_, ambiguous := errors.AsType[*AmbiguousError](err)
			assert.True(t, ambiguous, "got %v", err)
			assert.Equal(t, 1, sc.calls())
		})
	}
}

func TestReplyWithoutOKIsNotASlackError(t *testing.T) {
	sc := &script{steps: []step{reply("{}")}}
	c, _, _ := newTestClient(t, sc, nil)
	_, err := c.Call(t.Context(), "users.list", Read, nil)
	_, isTransport := errors.AsType[*TransportError](err)
	assert.True(t, isTransport, "got %v", err)
}

func TestMutationWithUnexpectedStatusIsAmbiguous(t *testing.T) {
	sc := &script{steps: []step{{status: http.StatusBadRequest}}}
	c, _, _ := newTestClient(t, sc, nil)
	_, err := c.Call(t.Context(), "chat.postMessage", Mutation, nil)
	_, ambiguous := errors.AsType[*AmbiguousError](err)
	assert.True(t, ambiguous, "got %v", err)
}

func TestRedirectsAreNeverFollowed(t *testing.T) {
	for _, mode := range []Mode{Read, Mutation} {
		sc := &script{steps: []step{{
			status: http.StatusTemporaryRedirect,
			header: http.Header{"Location": {"https://evil.example.com/api/chat.postMessage"}},
		}}}
		c, _, _ := newTestClient(t, sc, nil)
		_, err := c.Call(t.Context(), "chat.postMessage", mode, nil)
		require.Error(t, err)
		require.Equal(t, 1, sc.calls(), "mode %d: the form must not be resent", mode)
		assert.Equal(t, "acme.slack.com", sc.reqs[0].URL.Host)
	}
}

// blockingBody never yields data until the test ends.
type blockingBody struct{ done <-chan struct{} }

func (b blockingBody) Read([]byte) (int, error) { <-b.done; return 0, io.ErrUnexpectedEOF }

func TestRateLimitPushesBeforeTheBodyIsRead(t *testing.T) {
	done := make(chan struct{})
	t.Cleanup(func() { close(done) })
	sc := &script{steps: []step{
		{status: http.StatusTooManyRequests, header: retryAfter("4"), bodyReader: blockingBody{done}},
		reply(`{"ok":true}`),
	}}
	c, clock, _ := newTestClient(t, sc, nil)
	start := clock.Now()
	result := make(chan error, 1)
	go func() {
		_, err := c.Call(t.Context(), "users.list", Read, nil)
		result <- err
	}()
	select {
	case err := <-result:
		require.NoError(t, err)
	case <-time.After(2 * time.Second):
		t.Fatal("the client waited on a 429 body")
	}
	assert.False(t, clock.Now().Before(start.Add(4*time.Second)))
}

// gatedCreds blocks the first Session call until released.
type gatedCreds struct {
	release chan struct{}
	first   chan struct{}
}

func (g *gatedCreds) Session(ctx context.Context) (Session, error) {
	select {
	case g.first <- struct{}{}:
		select {
		case <-g.release:
		case <-ctx.Done():
			return Session{}, ctx.Err()
		}
	default:
	}
	return testSession(), nil
}

func TestSlowCredentialsDoNotBreakSpacing(t *testing.T) {
	creds := &gatedCreds{release: make(chan struct{}), first: make(chan struct{}, 1)}
	sc := &script{steps: []step{reply(`{"ok":true}`), reply(`{"ok":true}`)}}
	clock := newFakeClock(false)
	c, _, _ := newTestClient(t, sc, func(o *Options) { o.Credentials = creds; o.Clock = clock })

	slow := make(chan error, 1)
	go func() { _, err := c.Call(t.Context(), "users.list", Read, nil); slow <- err }()
	require.Eventually(t, func() bool { return len(creds.first) == 1 }, time.Second, time.Millisecond)

	_, err := c.Call(t.Context(), "users.info", Read, nil)
	require.NoError(t, err)
	require.Equal(t, 1, sc.calls())

	close(creds.release)
	waitTimers(t, clock, 1)
	assert.Equal(t, 1, sc.calls(), "the slow caller still waits a full interval")
	clock.Advance(DefaultInterval)
	require.NoError(t, <-slow)
	assert.Equal(t, 2, sc.calls())
}
