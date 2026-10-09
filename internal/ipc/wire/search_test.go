package wire

import (
	"encoding/json"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/failure"
)

func TestSearchQueryRoundTrip(t *testing.T) {
	q := SearchQuery{
		Query: "deploy failed", Channels: []string{"#general", "C2"}, DMs: []string{"Doe, Jane"}, Users: []string{"U1"},
		Kinds: []string{"dm"}, Since: "1791158400.000000", Until: "1791244799.999999", IncludeUnjoined: true, Limit: 500,
	}
	got, err := ParseSearchQuery(q.Values())
	require.NoError(t, err)
	assert.Equal(t, q, got)

	got, err = ParseSearchQuery(SearchQuery{Query: "x"}.Values())
	require.NoError(t, err)
	assert.Equal(t, SearchQuery{Query: "x"}, got, "no limit means the trimmed default")
}

func TestSearchQueryRejects(t *testing.T) {
	for name, v := range map[string]url.Values{
		"empty query":  {"q": {""}},
		"zero limit":   {"q": {"x"}, "limit": {"0"}},
		"text limit":   {"q": {"x"}, "limit": {"many"}},
		"bad unjoined": {"q": {"x"}, "include_unjoined": {"maybe"}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := ParseSearchQuery(v)
			assert.Equal(t, failure.Usage, failure.From(err).Class)
		})
	}
}

func TestSearchResultFieldsArePinned(t *testing.T) {
	raw, err := json.Marshal(SearchResult{
		Results: []SearchConversation{{Weeks: []SearchWeek{{Days: []SearchDay{{Units: []SearchUnit{{
			Messages: []Message{{}}, Padding: &SearchPadding{},
		}}}}}}}},
		Footers: []SearchFooter{{Kind: FooterHydrating, Count: 1, Conversations: []string{"C1"}}},
	})
	require.NoError(t, err)
	assert.JSONEq(t, `{
		"status": "", "truncated": false, "dropped": 0, "retrieval_capped": null, "freshness": null,
		"query_duration_ms": 0,
		"footers": [{"kind": "hydrating", "count": 1, "conversations": ["C1"]}],
		"results": [{"conversation": "", "kind": "", "weeks": [{"week": "", "from": "", "to": "", "days": [
			{"date": "", "units": [{"kind": "", "messages": [{"conversation": "", "ts": "", "author": {"id": ""}, "text": "", "permalink": ""}],
				"padding": {}}]}]}]}]
	}`, string(raw))
}
