package slackref_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/slackref"
)

func TestParse(t *testing.T) {
	for _, tc := range []struct{ url, workspace, team, conversation, ts, thread string }{
		{"https://sample.slack.com/archives/C123", "sample.slack.com", "", "C123", "", ""},
		{"https://SAMPLE.slack.com/archives/D123/", "sample.slack.com", "", "D123", "", ""},
		{"https://sample.slack.com/archives/G123/p1700000000000001", "sample.slack.com", "", "G123", "1700000000.000001", ""},
		{"https://sample.slack.com/archives/C123/p1700000000000002?thread_ts=1700000000.000001&cid=C123", "sample.slack.com", "", "C123", "1700000000.000002", "1700000000.000001"},
		{"https://app.slack.com/client/T123/C123", "", "T123", "C123", "", ""},
		{"https://app.slack.com/client/T123/C123/p1700000000000002", "", "T123", "C123", "1700000000.000002", ""},
		{"https://app.slack.com/client/T123/C123?message_ts=1700000000.000002&thread_ts=1700000000.000001", "", "T123", "C123", "1700000000.000002", "1700000000.000001"},
		{"https://app.slack.com/client/T123/C123/thread/C123-1700000000.000001?message_ts=1700000000.000002", "", "T123", "C123", "1700000000.000002", "1700000000.000001"},
		{"https://app.slack.com/client/T123/C123?message_ts=1700000000.000000001", "", "T123", "C123", "1700000000.000000001", ""},
	} {
		t.Run(tc.url, func(t *testing.T) {
			r, err := slackref.Parse(tc.url)
			require.NoError(t, err)
			assert.Equal(t, slackref.Reference{Identity: slackref.Identity{Workspace: tc.workspace, TeamID: tc.team}, Conversation: tc.conversation, TS: tc.ts, ThreadTS: tc.thread}, r)
		})
	}
}

func TestRejectMalformedOrConflicting(t *testing.T) {
	for _, u := range []string{
		"http://sample.slack.com/archives/C1", "https://sample.slack.com.evil.test/archives/C1",
		"https://sample.slack.com:443/archives/C1", "https://user@sample.slack.com/archives/C1",
		"https://sample.slack.com/archives/C1#secret", "https://sample.slack.com/archives/C1/p170000000000000x",
		"https://sample.slack.com/archives/C1/p170000000000001", "https://sample.slack.com/archives/",
		"https://sample.slack.com/archives/not-id", "https://sample.slack.com/archives/C1/extra/path",
		"https://sample.slack.com/archives/C1?cid=C2", "https://sample.slack.com/archives/C1?cid=C1&cid=C2",
		"https://sample.slack.com/archives/C1?channel=C2", "https://sample.slack.com/archives/C1?thread_ts=bad",
		"https://sample.slack.com/archives/C1?thread_ts=1.1&thread_ts=1.2", "https://sample.slack.com/archives/C1?message_ts=1e9",
		"https://sample.slack.com/archives/C1?thread_ts=%ZZ", "https://sample.slack.com/archives/C1/p1700000000000001?message_ts=1700000000.000002",
		"https://app.slack.com/client/T1/C1/thread/C2-1700000000.000001",
		"https://app.slack.com/client/T1/C1/thread/C1-1700000000.000001?thread_ts=1700000000.000002",
		"https://app.slack.com/client/T1", "https://app.slack.com/client/invalid/C1", "https://app.slack.com/archives/C1",
	} {
		t.Run(u, func(t *testing.T) {
			_, err := slackref.Parse(u)
			require.Error(t, err)
			assert.Equal(t, failure.Usage, failure.From(err).Class)
			assert.NotContains(t, err.Error(), u)
		})
	}
}

func TestIdentityFence(t *testing.T) {
	for _, i := range []slackref.Identity{{}, {Workspace: "sample.slack.com"}, {TeamID: "T1"}, {Workspace: "SAMPLE.slack.com", TeamID: "T1"}} {
		require.NoError(t, i.Validate("T1", "sample.slack.com"))
	}
	for _, i := range []slackref.Identity{{Workspace: "other.slack.com"}, {TeamID: "T2"}, {Workspace: "sample.slack.com", TeamID: "T2"}} {
		err := i.Validate("T1", "sample.slack.com")
		require.Error(t, err)
		assert.Equal(t, failure.Usage, failure.From(err).Class)
	}
}
