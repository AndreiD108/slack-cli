package slackapi

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRequestShape(t *testing.T) {
	sc := &script{steps: []step{reply(`{"ok":true}`)}}
	c, _, _ := newTestClient(t, sc, nil)
	_, err := c.Call(t.Context(), "conversations.history", Read, url.Values{"channel": {"C1"}})
	require.NoError(t, err)

	req := sc.reqs[0]
	assert.Equal(t, http.MethodPost, req.Method)
	assert.Equal(t, "https://acme.slack.com/api/conversations.history", req.URL.String())
	assert.Equal(t, "application/x-www-form-urlencoded", req.Header.Get("Content-Type"))
	assert.Equal(t, "d=xoxd-AbC%2FdEf%2BGhI%3D", req.Header.Get("Cookie"), "d must be URL-encoded; Slack rejects the raw form")
	assert.Empty(t, req.Header.Get("Authorization"))
	assert.Equal(t, url.Values{"token": {testXOXC}, "channel": {"C1"}}, sc.forms[0])
}

func TestCallerParamsAreNotMutated(t *testing.T) {
	sc := &script{steps: []step{reply(`{"ok":true}`)}}
	c, _, _ := newTestClient(t, sc, nil)
	params := url.Values{"channel": {"C1"}}
	_, err := c.Call(t.Context(), "conversations.history", Read, params)
	require.NoError(t, err)
	assert.Equal(t, url.Values{"channel": {"C1"}}, params)
}

func TestCredentialsOnlyGoToSlackHosts(t *testing.T) {
	for _, host := range []string{"evil.example.com", "acme.slack.com.evil.io", "", "https://acme.slack.com", "acme.slack.com/x"} {
		t.Run(host, func(t *testing.T) {
			sc := &script{}
			c, _, _ := newTestClient(t, sc, func(o *Options) {
				o.Credentials = staticCreds{Session{Workspace: host, XOXC: testXOXC, XOXD: testXOXD}}
			})
			_, err := c.Call(t.Context(), "auth.test", Read, nil)
			require.Error(t, err)
			assert.Zero(t, sc.calls())
		})
	}
	for _, host := range []string{"acme.slack.com", "acme.enterprise.slack.com", "team-1.slack.com"} {
		assert.True(t, workspaceHost.MatchString(host), host)
	}
}

func TestSlackErrorMapping(t *testing.T) {
	for _, code := range []string{"invalid_auth", "not_authed", "account_inactive", "token_revoked"} {
		t.Run(code, func(t *testing.T) {
			sc := &script{steps: []step{reply(`{"ok":false,"error":"` + code + `"}`)}}
			c, _, _ := newTestClient(t, sc, nil)
			_, err := c.Call(t.Context(), "auth.test", Read, nil)
			require.ErrorIs(t, err, ErrSessionInvalid)
			sie, ok := errors.AsType[*SessionInvalidError](err)
			require.True(t, ok)
			assert.Equal(t, code, sie.Code)
			assert.Equal(t, uint64(7), sie.Generation)
			assert.Equal(t, 1, sc.calls(), "session errors are not retried")
		})
	}

	sc := &script{steps: []step{reply(`{"ok":false,"error":"channel_not_found"}`)}}
	c, _, _ := newTestClient(t, sc, nil)
	_, err := c.Call(t.Context(), "conversations.history", Read, nil)
	se, ok := errors.AsType[*SlackError](err)
	require.True(t, ok, "got %v", err)
	assert.Equal(t, "channel_not_found", se.Code)
	require.NotErrorIs(t, err, ErrSessionInvalid)

	sc = &script{steps: []step{reply(`{"ok":false}`)}}
	c, _, _ = newTestClient(t, sc, nil)
	_, err = c.Call(t.Context(), "users.list", Read, nil)
	se, ok = errors.AsType[*SlackError](err)
	require.True(t, ok)
	assert.Equal(t, "unknown_error", se.Code)
}

func TestMalformedReplyNeverQuotesTheBody(t *testing.T) {
	const marker = "private-message-words"
	for name, body := range map[string]string{
		"not json":   `<html>` + marker + `</html>`,
		"wrong type": `{"ok":true,"messages":"` + marker + `"}`,
	} {
		t.Run(name, func(t *testing.T) {
			sc := &script{steps: []step{reply(body)}}
			c, _, logs := newTestClient(t, sc, nil)
			_, err := c.History(t.Context(), HistoryParams{Channel: "C1"})
			te, ok := errors.AsType[*TransportError](err)
			require.True(t, ok, "got %v", err)
			assert.Equal(t, 1, sc.calls(), "a malformed 200 reply is not retried")
			assert.NotContains(t, err.Error(), marker)
			assert.NotContains(t, logs.String(), marker)
			assert.Equal(t, http.StatusOK, te.Status)
		})
	}
}

func TestCookieRotationIsReportedAndCounted(t *testing.T) {
	expires := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	header := http.Header{"Set-Cookie": {
		"d=xoxd-NeW%2Fvalue; Path=/; Domain=.slack.com; Expires=" + expires.Format(http.TimeFormat),
		"d-s=1791502514; Path=/",
	}}
	sc := &script{steps: []step{
		{status: 200, body: `{"ok":true}`, header: header},
		{status: 200, body: `{"ok":true}`, header: http.Header{"Set-Cookie": {"d=" + url.QueryEscape(testXOXD)}}},
		{status: 200, body: `{"ok":true}`, header: http.Header{"Set-Cookie": {"d=; Max-Age=0"}}},
	}}
	var got []Rotation
	c, _, logs := newTestClient(t, sc, func(o *Options) { o.OnRotation = func(r Rotation) { got = append(got, r) } })
	for range 3 {
		_, err := c.Call(t.Context(), "users.list", Read, nil)
		require.NoError(t, err)
	}
	require.Len(t, got, 1, "same value and deletions are not rotations")
	assert.Equal(t, Rotation{Method: "users.list", Generation: 7, XOXD: "xoxd-NeW/value", Expires: expires}, got[0])
	assert.Equal(t, int64(1), c.Rotations())
	assert.Contains(t, logs.String(), "slack set a new d cookie")
	assert.NotContains(t, logs.String(), "NeW")
}

func TestRawJSONKeepsUnmodeledFields(t *testing.T) {
	body := `{"ok":true,"messages":[{"type":"message","ts":"1.000100","text":"hi","blocks":[{"type":"rich_text"}]}],` +
		`"has_more":true,"pin_count":2,"response_metadata":{"next_cursor":"bmV4dA=="}}`
	sc := &script{steps: []step{reply(body)}}
	c, _, _ := newTestClient(t, sc, nil)
	page, err := c.History(t.Context(), HistoryParams{Channel: "C1"})
	require.NoError(t, err)
	assert.JSONEq(t, body, string(page.Raw))
	require.Len(t, page.Messages, 1)
	assert.Equal(t, "1.000100", page.Messages[0].TS)
	assert.JSONEq(t, `{"type":"message","ts":"1.000100","text":"hi","blocks":[{"type":"rich_text"}]}`, string(page.Messages[0].Raw))
	assert.True(t, page.HasMore)
	assert.Equal(t, "bmV4dA==", page.Metadata.NextCursor)
	assert.Equal(t, "999", sc.forms[0].Get("limit"))
}

func TestPagesFollowCursorUntilEmpty(t *testing.T) {
	sc := &script{steps: []step{
		reply(`{"ok":true,"messages":[{"ts":"3"}],"response_metadata":{"next_cursor":"c2"}}`),
		reply(`{"ok":true,"messages":[{"ts":"2"}],"response_metadata":{"next_cursor":"c3"}}`),
		reply(`{"ok":true,"messages":[{"ts":"1"}],"response_metadata":{"next_cursor":""}}`),
	}}
	c, _, _ := newTestClient(t, sc, nil)
	var ts []string
	for page, err := range c.HistoryPages(t.Context(), HistoryParams{Channel: "C1", Oldest: "0.5"}) {
		require.NoError(t, err)
		ts = append(ts, page.Messages[0].TS)
	}
	assert.Equal(t, []string{"3", "2", "1"}, ts)
	assert.Equal(t, []string{"", "c2", "c3"}, []string{sc.forms[0].Get("cursor"), sc.forms[1].Get("cursor"), sc.forms[2].Get("cursor")})
	for _, f := range sc.forms {
		assert.Equal(t, "0.5", f.Get("oldest"), "every page keeps the window")
	}
}

func TestPagesStopOnRepeatedCursor(t *testing.T) {
	fetches := 0
	var errs []error
	for _, err := range Pages(t.Context(), "", func(context.Context, string) (int, string, error) {
		fetches++
		return fetches, "same", nil
	}) {
		errs = append(errs, err)
	}
	assert.Equal(t, 2, fetches)
	require.Len(t, errs, 3)
	require.Error(t, errs[2])
	assert.Contains(t, errs[2].Error(), "twice")
}

func TestPagesStopWhenConsumerBreaks(t *testing.T) {
	fetches := 0
	for _, err := range Pages(t.Context(), "", func(context.Context, string) (int, string, error) {
		fetches++
		return fetches, "next" + strings.Repeat("x", fetches), nil
	}) {
		require.NoError(t, err)
		break
	}
	assert.Equal(t, 1, fetches)
}

func TestPagesStopOnError(t *testing.T) {
	sc := &script{steps: []step{
		reply(`{"ok":true,"members":[{"id":"U1"}],"response_metadata":{"next_cursor":"c2"}}`),
		reply(`{"ok":false,"error":"invalid_cursor"}`),
	}}
	c, _, _ := newTestClient(t, sc, nil)
	var ids []string
	var last error
	for page, err := range c.UsersListPages(t.Context(), 0, "") {
		if err != nil {
			last = err
			continue
		}
		ids = append(ids, page.Members[0].ID)
	}
	assert.Equal(t, []string{"U1"}, ids)
	se, ok := errors.AsType[*SlackError](last)
	require.True(t, ok, "got %v", last)
	assert.Equal(t, "invalid_cursor", se.Code)
}
