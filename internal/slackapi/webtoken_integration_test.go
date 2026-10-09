//go:build integration

package slackapi_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/fakeslack"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
)

func cookieOnly() slackapi.Session {
	return slackapi.Session{Workspace: "acme-fixture.slack.com", XOXD: xoxd, Generation: 1}
}

func TestWebTokenFromRedirectPage(t *testing.T) {
	srv, c, logs := setup(t, cookieOnly())
	srv.SetWebPage("T0ACME")

	tok, err := c.WebToken(t.Context())
	require.NoError(t, err)
	assert.Equal(t, xoxc, tok.XOXC)
	assert.Equal(t, "T0ACME", tok.TeamID)

	reqs := srv.RequestsFor("ssb/redirect")
	require.Len(t, reqs, 1)
	assert.Equal(t, "d=xoxd-Fix%2Fture%2BValue%3D%3D", reqs[0].Cookie)
	assert.NotContains(t, logs.String(), "xoxc-")
}

func TestWebTokenWithoutTeam(t *testing.T) {
	srv, c, _ := setup(t, cookieOnly())
	srv.SetWebPage("")
	tok, err := c.WebToken(t.Context())
	require.NoError(t, err)
	assert.Empty(t, tok.TeamID)
}

func TestWebTokenRejectedCookie(t *testing.T) {
	s := cookieOnly()
	s.XOXD = "xoxd-wrong"
	_, c, _ := setup(t, s)
	_, err := c.WebToken(t.Context())
	require.ErrorIs(t, err, slackapi.ErrSessionInvalid)
	var inv *slackapi.SessionInvalidError
	require.ErrorAs(t, err, &inv)
	assert.Equal(t, "cookie_rejected", inv.Code)
}

func TestWebTokenFailures(t *testing.T) {
	tests := map[string]struct {
		fault fakeslack.Fault
		check func(t *testing.T, err error)
	}{
		"server error": {fakeslack.Status(http.StatusBadGateway), func(t *testing.T, err error) {
			var te *slackapi.TransportError
			require.ErrorAs(t, err, &te)
			assert.Equal(t, http.StatusBadGateway, te.Status)
		}},
		"rate limited": {fakeslack.RateLimit("7"), func(t *testing.T, err error) {
			var rl *slackapi.RateLimitedError
			require.ErrorAs(t, err, &rl)
			assert.Equal(t, "7s", rl.RetryAfter.String())
		}},
		"page without token": {fakeslack.Status(http.StatusOK), func(t *testing.T, err error) {
			var te *slackapi.TransportError
			require.ErrorAs(t, err, &te)
			assert.Contains(t, te.Reason, "no xoxc api_token")
		}},
		"reset": {fakeslack.Reset(), func(t *testing.T, err error) {
			var te *slackapi.TransportError
			require.ErrorAs(t, err, &te)
			assert.NotErrorIs(t, err, slackapi.ErrSessionInvalid)
		}},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			srv, c, _ := setup(t, cookieOnly())
			srv.Inject("ssb/redirect", tc.fault)
			_, err := c.WebToken(t.Context())
			tc.check(t, err)
		})
	}
}

func TestWebTokenRefusesNonSlackHost(t *testing.T) {
	c := slackapi.New(slackapi.Options{Credentials: creds{slackapi.Session{Workspace: "evil.example.com", XOXD: xoxd}}})
	_, err := c.WebToken(t.Context())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not a *.slack.com host")
}
