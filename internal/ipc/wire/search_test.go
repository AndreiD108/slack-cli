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
		Mode: SearchKeyword, Sort: SearchNewest, All: true,
	}
	got, err := ParseSearchQuery(q.Values())
	require.NoError(t, err)
	assert.Equal(t, q, got)

	got, err = ParseSearchQuery(SearchQuery{Query: "x"}.Values())
	require.NoError(t, err)
	assert.Equal(t, SearchQuery{Query: "x"}, got, "no limit means the trimmed default")

	got, err = ParseSearchQuery(SearchQuery{Query: "x", Monitoring: true}.Values())
	require.NoError(t, err)
	assert.Equal(t, SearchQuery{Query: "x", Monitoring: true}, got)
}

func TestSearchQueryRejects(t *testing.T) {
	for name, v := range map[string]url.Values{
		"empty query":             {"q": {""}},
		"zero limit":              {"q": {"x"}, "limit": {"0"}},
		"text limit":              {"q": {"x"}, "limit": {"many"}},
		"bad unjoined":            {"q": {"x"}, "include_unjoined": {"maybe"}},
		"bad monitoring":          {"q": {"x"}, "monitoring": {"maybe"}},
		"monitoring and unjoined": {"q": {"x"}, "monitoring": {"true"}, "include_unjoined": {"true"}},
		"unknown sort":            {"q": {"x"}, "sort": {"recent"}},
		"unknown mode":            {"q": {"x"}, "mode": {"exact"}},
		"bad all":                 {"q": {"x"}, "all": {"maybe"}},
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
			Position: SearchPosition{From: 2, To: 3, Of: 9}, Parent: &Message{}, Messages: []Message{{}},
		}}}}}}}},
		Footers: []SearchFooter{{Kind: FooterHydrating, Count: 1, Conversations: []string{"C1"}}},
	})
	require.NoError(t, err)
	assert.JSONEq(t, `{
		"status": "", "tiers": null, "truncated": false, "dropped": 0, "retrieval_capped": null, "freshness": null,
		"query_duration_ms": 0,
		"footers": [{"kind": "hydrating", "count": 1, "conversations": ["C1"]}],
		"results": [{"conversation": "", "kind": "", "weeks": [{"week": "", "from": "", "to": "", "days": [
			{"date": "", "units": [{"kind": "", "position": {"from": 2, "to": 3, "of": 9},
				"parent": {"conversation": "", "ts": "", "author": {"id": ""}, "text": "", "permalink": ""},
				"messages": [{"conversation": "", "ts": "", "author": {"id": ""}, "text": "", "permalink": ""}]}]}]}]}]
	}`, string(raw))
}
