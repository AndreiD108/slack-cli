package wire

import "net/url"

// Conversation read routes; every one acts for the X-Slack-CLI-Login login.
const (
	PathConversations       = "/v1/conversations"         // list; ConversationsQuery
	PathConversationGet     = "/v1/conversations/get"     // ?id=
	PathConversationResolve = "/v1/conversations/resolve" // ?q=
	// PathConversationMonitoring sets the login's monitoring override; POST
	// ?id=&mode=; a local setting, no consent. Reply: ConversationReply.
	PathConversationMonitoring = "/v1/conversations/monitoring"
)

// Monitoring overrides; auto clears the override.
const (
	MonitoringAuto = "auto"
	MonitoringOn   = "on"
	MonitoringOff  = "off"
)

// Conversation kinds.
const (
	KindChannel = "channel"
	KindPrivate = "private"
	KindDM      = "dm"
	KindGroupDM = "group_dm"
)

// ConversationsQuery filters `conversations list`. Nil booleans do not filter.
type ConversationsQuery struct {
	Kinds        []string
	Joined       *bool
	Archived     *bool
	NameContains string
	Limit        int
	Cursor       string
}

// Values encodes q as query parameters.
func (q ConversationsQuery) Values() url.Values {
	v := url.Values{}
	for _, k := range q.Kinds {
		v.Add("kind", k)
	}
	setBool(v, "joined", q.Joined)
	setBool(v, "archived", q.Archived)
	setNonEmpty(v, "name_contains", q.NameContains)
	setLimit(v, q.Limit)
	setNonEmpty(v, "cursor", q.Cursor)
	return v
}

// ParseConversationsQuery decodes Values; a bad value is a usage failure.
func ParseConversationsQuery(v url.Values) (ConversationsQuery, error) {
	q := ConversationsQuery{Kinds: v["kind"], NameContains: v.Get("name_contains"), Cursor: v.Get("cursor")}
	for _, k := range q.Kinds {
		if k != KindChannel && k != KindPrivate && k != KindDM && k != KindGroupDM {
			return q, queryError("kind", k)
		}
	}
	var err error
	if q.Joined, err = parseBool(v, "joined"); err != nil {
		return q, err
	}
	if q.Archived, err = parseBool(v, "archived"); err != nil {
		return q, err
	}
	q.Limit, err = parseLimit(v, DefaultDirectoryLimit)
	return q, err
}

// Conversation is a channel, private channel, DM, or group DM.
type Conversation struct {
	ID          string `json:"id"`
	Name        string `json:"name,omitempty"` // empty for DMs; see members
	Kind        string `json:"kind"`
	Joined      bool   `json:"joined"`
	Archived    bool   `json:"archived"`
	Topic       string `json:"topic,omitempty"`
	Purpose     string `json:"purpose,omitempty"`
	MemberCount *int   `json:"member_count,omitempty"` // channels; as Slack last reported it
	External    bool   `json:"external"`               // shared with another organization (Slack Connect)
	Created     string `json:"created,omitempty"`      // RFC 3339
	// Monitoring is the effective search tier choice: true when the
	// conversation's chunks sit in the keyword-only monitoring tier that
	// `search --monitoring` reads and default search skips. Set by the rule
	// (nearly all stored messages are bot posts) unless overridden.
	Monitoring bool `json:"monitoring"`
	// MonitoringOverride is the login's `conversations monitoring` setting,
	// on or off; absent under auto.
	MonitoringOverride string `json:"monitoring_override,omitempty"`
	// Members are the participants of a DM or group DM.
	Members []MemberRef `json:"members,omitempty"`
}

// MemberRef names a member inside another record.
type MemberRef struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"` // display name, else real name, else handle
}

// ConversationList is the `conversations list` reply.
type ConversationList struct {
	Items      []Conversation `json:"items"`
	NextCursor string         `json:"next_cursor,omitempty"`
	Freshness  []Freshness    `json:"freshness,omitempty"`
}

// ConversationReply is the `conversations get` reply: the conversation, the
// login's read marker, and the freshness of both.
type ConversationReply struct {
	Conversation Conversation `json:"conversation"`
	// LastRead is the login's read marker: everything at or before it is
	// read. Absent when the archive has none.
	LastRead  string      `json:"last_read,omitempty"`
	Freshness []Freshness `json:"freshness,omitempty"`
}

// ConversationMatches is the `conversations resolve` reply: every exact match.
type ConversationMatches struct {
	Query     string              `json:"query"`
	Matches   []ConversationMatch `json:"matches"`
	Freshness []Freshness         `json:"freshness,omitempty"`
}

// ConversationMatch is one candidate and the field it matched: name, id, or
// dm (a DM with the member the query named).
type ConversationMatch struct {
	Conversation
	MatchedOn string `json:"matched_on"`
}
