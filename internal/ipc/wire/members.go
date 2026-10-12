package wire

import "net/url"

// Member read routes; every one acts for the X-Slack-CLI-Login login.
const (
	PathMembers       = "/v1/members"         // list; MembersQuery
	PathMemberGet     = "/v1/members/get"     // ?id=
	PathMemberResolve = "/v1/members/resolve" // ?q=
)

// MembersQuery filters `members list`. Nil booleans do not filter.
type MembersQuery struct {
	NameContains string
	Deleted      *bool
	Bot          *bool
	Limit        int
	Cursor       string
}

// Values encodes q as query parameters.
func (q MembersQuery) Values() url.Values {
	v := url.Values{}
	setNonEmpty(v, "name_contains", q.NameContains)
	setBool(v, "deleted", q.Deleted)
	setBool(v, "bot", q.Bot)
	setLimit(v, q.Limit)
	setNonEmpty(v, "cursor", q.Cursor)
	return v
}

// ParseMembersQuery decodes Values; a bad value is a usage failure.
func ParseMembersQuery(v url.Values) (MembersQuery, error) {
	q := MembersQuery{NameContains: v.Get("name_contains"), Cursor: v.Get("cursor")}
	var err error
	if q.Deleted, err = parseBool(v, "deleted"); err != nil {
		return q, err
	}
	if q.Bot, err = parseBool(v, "bot"); err != nil {
		return q, err
	}
	q.Limit, err = parseLimit(v, DefaultDirectoryLimit)
	return q, err
}

// Member is a workspace member, bot, or deactivated account.
type Member struct {
	ID          string `json:"id"`
	Handle      string `json:"handle"`
	DisplayName string `json:"display_name,omitempty"`
	RealName    string `json:"real_name,omitempty"`
	Email       string `json:"email,omitempty"`
	Title       string `json:"title,omitempty"`
	Timezone    string `json:"timezone,omitempty"` // IANA name
	Deleted     bool   `json:"deleted"`
	Bot         bool   `json:"bot"`
}

// MemberList is the `members list` reply.
type MemberList struct {
	Items      []Member    `json:"items"`
	NextCursor string      `json:"next_cursor,omitempty"`
	Freshness  []Freshness `json:"freshness,omitempty"`
}

// MemberReply is the `members get` reply.
type MemberReply struct {
	Member    Member      `json:"member"`
	Freshness []Freshness `json:"freshness,omitempty"`
}

// MemberMatches is the `members resolve` reply: every exact match.
type MemberMatches struct {
	Query     string        `json:"query"`
	Matches   []MemberMatch `json:"matches"`
	Freshness []Freshness   `json:"freshness,omitempty"`
}

// MemberMatch is one candidate and the fields the query matched exactly:
// id, handle, display_name, real_name, email.
type MemberMatch struct {
	Member
	MatchedOn []string `json:"matched_on"`
}
