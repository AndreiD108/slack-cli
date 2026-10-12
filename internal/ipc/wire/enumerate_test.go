package wire

import (
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/failure"
)

func TestMessagesQueryRoundTrip(t *testing.T) {
	no := false
	q := MessagesQuery{Users: []string{"U1", "B1"}, Types: []string{KindChannel, KindDM}, Joined: &no, Since: "1700000000.000001", Until: "1700000001.000001", Contains: "100% a_b", Limit: 1000, Cursor: "opaque", Full: true}
	got, err := ParseMessagesQuery(q.Values())
	require.NoError(t, err)
	assert.Equal(t, q, got)
	got, err = ParseMessagesQuery(url.Values{})
	require.NoError(t, err)
	assert.Equal(t, 50, got.Limit)
	assert.Nil(t, got.Joined)
	for _, v := range []url.Values{
		{"type": {"public"}},
		{"type": {"channel", "bad"}},
		{"user": {""}},
		{"joined": {"bad"}},
		{"full": {"bad"}},
		{"limit": {"0"}},
		{"limit": {"1001"}},
		{"since": {"yesterday"}},
		{"since": {"1700000002.000000"}, "until": {"1700000001.000000"}},
		{"contains": {""}},
	} {
		_, err := ParseMessagesQuery(v)
		require.Error(t, err)
		assert.Equal(t, failure.Usage, failure.From(err).Class)
	}
}

func TestHistoryQueryContains(t *testing.T) {
	q := HistoryQuery{Conversation: "C1", Contains: "Q&A", Limit: 50}
	got, err := ParseHistoryQuery(q.Values())
	require.NoError(t, err)
	assert.Equal(t, q, got)
	_, err = ParseHistoryQuery(url.Values{"conversation": {"C1"}, "contains": {""}})
	require.Error(t, err)
	assert.Equal(t, failure.Usage, failure.From(err).Class)
}
