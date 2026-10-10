package slackapi

import (
	"context"
	"net/url"
	"strconv"
	"strings"
)

// SearchLimit is the largest page search.messages serves.
const SearchLimit = 100

// SearchParams select a search.messages page. Query is Slack's search
// syntax (modifiers such as after:YYYY-MM-DD count as a query on their
// own). Pages are numbered from 1; Count is per page, default SearchLimit.
// Matches come newest first.
type SearchParams struct {
	Query string
	Page  int
	Count int
}

// SearchMatch is one search.messages match. Slack does not mark replies:
// ThreadTS comes from the permalink's thread_ts parameter, and a reply is a
// match whose TS differs from it.
type SearchMatch struct {
	TS        string `json:"ts"`
	Text      string `json:"text"`
	User      string `json:"user"`
	Permalink string `json:"permalink"`
	Channel   struct {
		ID string `json:"id"`
	} `json:"channel"`
}

// ThreadTS is the thread the match belongs to; "" for a top-level message.
func (m SearchMatch) ThreadTS() string {
	u, err := url.Parse(m.Permalink)
	if err != nil {
		return ""
	}
	return u.Query().Get("thread_ts")
}

// SearchPage is one search.messages page.
type SearchPage struct {
	Matches []SearchMatch
	Total   int // matches of the whole query
	Page    int
	Pages   int
}

// SearchMessages fetches one search.messages page, newest match first.
func (c *Client) SearchMessages(ctx context.Context, p SearchParams) (*SearchPage, error) {
	v := url.Values{
		"query": {strings.TrimSpace(p.Query)}, "sort": {"timestamp"}, "sort_dir": {"desc"},
		"count": {strconv.Itoa(orDefault(p.Count, SearchLimit))}, "page": {strconv.Itoa(orDefault(p.Page, 1))},
	}
	var out struct {
		Messages struct {
			Total   int           `json:"total"`
			Matches []SearchMatch `json:"matches"`
			Paging  struct {
				Page  int `json:"page"`
				Pages int `json:"pages"`
			} `json:"paging"`
		} `json:"messages"`
	}
	if _, err := c.callInto(ctx, "search.messages", v, &out); err != nil {
		return nil, err
	}
	m := out.Messages
	return &SearchPage{Matches: m.Matches, Total: m.Total, Page: m.Paging.Page, Pages: m.Paging.Pages}, nil
}
