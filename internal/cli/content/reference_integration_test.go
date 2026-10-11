//go:build integration

package content_test

import (
	"strings"
	"testing"

	"github.com/AndreiD108/slack-cli/internal/fakeslack"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testURLReads(t *testing.T, e *env, srv *fakeslack.Server, at func(int) string) {
	t.Helper()
	require.Zero(t, e.run("sync", "disable").code)
	e.put("other", "T0OTHER", "U0OTHER", fakeXOXC, fakeXOXD)
	require.Zero(t, e.run("sync", "disable", "--login", "other").code)
	require.Zero(t, e.run("auth", "use", "sim").code)
	before := len(srv.Requests())
	archive := "https://sim.slack.com/archives/C1"
	link := func(i int) string { return archive + "/p" + strings.ReplaceAll(at(i), ".", "") }
	app := "https://app.slack.com/client/T0READ/C1"
	for _, tc := range []struct {
		name    string
		id, url []string
	}{
		{"channel history", []string{"messages", "history", "C1", "--limit", "2"}, []string{"messages", "history", archive, "--limit", "2"}},
		{"message history ignores anchor", []string{"messages", "history", "C1", "--replies"}, []string{"messages", "history", link(10), "--replies"}},
		{"bounded history", []string{"messages", "history", "C1", "--since", at(10), "--until", at(11), "--replies"}, []string{"messages", "history", app, "--since", at(10), "--until", at(11), "--replies"}},
		{"parent", []string{"messages", "get", "C1", at(4)}, []string{"messages", "get", link(4)}},
		{"reply anchor", []string{"messages", "get", "C1", at(10), "--full"}, []string{"messages", "get", link(10) + "?thread_ts=" + at(4) + "&cid=C1", "--full"}},
		{"around reply", []string{"messages", "around", "C1", at(10), "--before", "1", "--after", "0"}, []string{"messages", "around", link(10) + "?thread_ts=" + at(4), "--before", "1", "--after", "0"}},
		{"around parent", []string{"messages", "around", "C1", at(4)}, []string{"messages", "around", app + "?message_ts=" + at(4)}},
		{"explicit thread", []string{"threads", "replies", "C1", at(4), "--limit", "1"}, []string{"threads", "replies", link(30) + "?thread_ts=" + at(4), "--limit", "1"}},
		{"stored reply resolves thread", []string{"threads", "replies", "C1", at(4)}, []string{"threads", "replies", link(10)}},
		{"app thread", []string{"threads", "replies", "C1", at(4)}, []string{"threads", "replies", app + "/thread/C1-" + at(4) + "?message_ts=" + at(10)}},
		{"app reply", []string{"messages", "get", "C1", at(10)}, []string{"messages", "get", app + "/thread/C1-" + at(4) + "?message_ts=" + at(10)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var want, got map[string]any
			e.run(tc.id...).decode(t, &want)
			e.run(tc.url...).decode(t, &got)
			assert.Equal(t, want, got)
		})
	}
	for _, cmd := range [][]string{{"messages", "get"}, {"messages", "around"}, {"messages", "history"}, {"threads", "replies"}} {
		for _, u := range []string{strings.Replace(link(10), "sim.slack.com", "other.slack.com", 1), "https://app.slack.com/client/T0OTHER/C1?message_ts=" + at(10)} {
			r := e.run(append(append([]string{}, cmd...), u)...)
			assert.Equal(t, "usage", r.failure(t)["class"])
		}
	}
	for _, cmd := range []string{"get", "around"} {
		r := e.run("messages", cmd, link(30))
		assert.Equal(t, "not_found", r.failure(t)["class"])
	}
	require.Zero(t, e.run("auth", "use", "other").code)
	assert.Equal(t, "usage", e.run("messages", "get", link(10)).failure(t)["class"])
	var got map[string]any
	e.run("messages", "get", link(10), "--login", "sim").decode(t, &got)
	e.run("auth", "status").decode(t, &got)
	assert.Equal(t, "other", got["name"])
	assert.Len(t, srv.Requests(), before, "URL reads must not contact Slack")
}
