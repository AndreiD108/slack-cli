package fakeslack

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func post(t *testing.T, s *Server, method, token, cookie string) string {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, s.URL+"/api/"+method,
		strings.NewReader(url.Values{"token": {token}}.Encode()))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	var env struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	require.NoError(t, json.Unmarshal(body, &env))
	if env.OK {
		return "ok"
	}
	return env.Error
}

func TestAuthMirrorsSlack(t *testing.T) {
	const xoxd = "xoxd-a/b+c="
	s := New("xoxc-1", xoxd)
	t.Cleanup(s.Close)
	s.ServeFixtures()

	assert.Equal(t, "ok", post(t, s, "auth.test", "xoxc-1", "d="+url.QueryEscape(xoxd)))
	assert.Equal(t, "invalid_auth", post(t, s, "auth.test", "xoxc-1", "d="+xoxd), "Slack rejects an unencoded d")
	assert.Equal(t, "invalid_auth", post(t, s, "auth.test", "xoxc-2", "d="+url.QueryEscape(xoxd)))
	assert.Equal(t, "invalid_auth", post(t, s, "auth.test", "xoxc-1", ""))
	assert.Equal(t, "not_authed", post(t, s, "auth.test", "", "d="+url.QueryEscape(xoxd)))
	assert.Equal(t, "unknown_method", post(t, s, "nope.nope", "xoxc-1", "d="+url.QueryEscape(xoxd)))
}

func TestFixturesAreValidAndSynthetic(t *testing.T) {
	for _, name := range []string{
		"auth.test.json", "client.userBoot.json", "client.counts.json", "conversations.list.json",
		"conversations.history.page1.json", "conversations.history.page2.json", "conversations.replies.json",
		"users.list.page1.json", "users.list.page2.json", "users.info.json",
	} {
		b := Fixture(name)
		assert.True(t, json.Valid(b), name)
		assert.NotRegexp(t, `xox[a-z]-`, string(b), name)
		assert.NotContains(t, string(b), "smokeworkspace", name)
	}
}
