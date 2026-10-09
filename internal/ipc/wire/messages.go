package wire

import (
	"encoding/json"
	"net/url"
)

// Message read routes; every one acts for the X-Slack-CLI-Login login.
const (
	PathMessagesHistory = "/v1/messages/history" // HistoryQuery
	PathMessageGet      = "/v1/messages/get"     // ?conversation=&ts=
	PathThreadReplies   = "/v1/threads/replies"  // RepliesQuery
)

// Cursor commands.
const (
	CommandConversationsList = "conversations list"
	CommandMembersList       = "members list"
	CommandMessagesHistory   = "messages history"
	CommandThreadsReplies    = "threads replies"
)

// HistoryQuery selects top-level messages of one conversation, newest first.
// Since and Until are inclusive Slack timestamps.
type HistoryQuery struct {
	Conversation string
	Since        string
	Until        string
	Limit        int
	Cursor       string
}

// Values encodes q as query parameters.
func (q HistoryQuery) Values() url.Values {
	v := url.Values{"conversation": {q.Conversation}}
	setNonEmpty(v, "since", q.Since)
	setNonEmpty(v, "until", q.Until)
	setLimit(v, q.Limit)
	setNonEmpty(v, "cursor", q.Cursor)
	return v
}

// ParseHistoryQuery decodes Values; a bad value is a usage failure.
func ParseHistoryQuery(v url.Values) (HistoryQuery, error) {
	q := HistoryQuery{Since: v.Get("since"), Until: v.Get("until"), Cursor: v.Get("cursor")}
	var err error
	if q.Conversation, err = required(v, "conversation", CommandMessagesHistory); err != nil {
		return q, err
	}
	q.Limit, err = parseLimit(v, DefaultHistoryLimit)
	return q, err
}

// RepliesQuery selects one thread: its parent, then replies oldest first.
type RepliesQuery struct {
	Conversation string
	ThreadTS     string
	Limit        int
	Cursor       string
}

// Values encodes q as query parameters.
func (q RepliesQuery) Values() url.Values {
	v := url.Values{"conversation": {q.Conversation}, "thread_ts": {q.ThreadTS}}
	setLimit(v, q.Limit)
	setNonEmpty(v, "cursor", q.Cursor)
	return v
}

// ParseRepliesQuery decodes Values; a bad value is a usage failure.
func ParseRepliesQuery(v url.Values) (RepliesQuery, error) {
	q := RepliesQuery{Cursor: v.Get("cursor")}
	var err error
	if q.Conversation, err = required(v, "conversation", CommandThreadsReplies); err != nil {
		return q, err
	}
	if q.ThreadTS, err = required(v, "thread_ts", CommandThreadsReplies); err != nil {
		return q, err
	}
	q.Limit, err = parseLimit(v, DefaultRepliesLimit)
	return q, err
}

// Message is one stored message.
type Message struct {
	Conversation string     `json:"conversation"`
	TS           string     `json:"ts"`
	ThreadTS     string     `json:"thread_ts,omitempty"` // set on thread parents and replies
	ReplyCount   int        `json:"reply_count,omitempty"`
	LatestReply  string     `json:"latest_reply,omitempty"`
	Author       MemberRef  `json:"author"` // a user id, or a bot id (B...) for bot posts
	Subtype      string     `json:"subtype,omitempty"`
	Text         string     `json:"text"` // Slack mrkdwn as sent: <@U...>, <#C...|name>, <url|label>
	Deleted      bool       `json:"deleted,omitempty"`
	EditedTS     string     `json:"edited_ts,omitempty"`
	Mentions     []Mention  `json:"mentions,omitempty"`
	Links        []Link     `json:"links,omitempty"`
	Files        []File     `json:"files,omitempty"`
	Reactions    []Reaction `json:"reactions,omitempty"`
	// Blocks and Attachments are Slack's raw structures.
	Blocks      json.RawMessage `json:"blocks,omitempty"`
	Attachments json.RawMessage `json:"attachments,omitempty"`
	Permalink   string          `json:"permalink"`
}

// Mention types.
const (
	MentionUser      = "user"
	MentionChannel   = "channel"
	MentionUsergroup = "usergroup"
	MentionBroadcast = "broadcast" // @here, @channel, @everyone; ID is the word
)

// Mention is a member, conversation, group, or broadcast the message names.
type Mention struct {
	Type string `json:"type"`
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

// Link is a URL in the message.
type Link struct {
	URL   string `json:"url"`
	Label string `json:"label,omitempty"`
}

// File is attached file metadata; the archive does not hold file bodies.
type File struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Mimetype string `json:"mimetype,omitempty"`
	Size     int64  `json:"size"`
}

// Reaction is one emoji on a message and who added it.
type Reaction struct {
	Name    string   `json:"name"`
	Count   int      `json:"count"`
	Members []string `json:"members"`
}

// MessageList is the `messages history` and `threads replies` reply.
type MessageList struct {
	Items      []Message `json:"items"`
	NextCursor string    `json:"next_cursor,omitempty"`
	// LastRead (threads replies) is the login's read marker in the thread;
	// absent when the archive has none.
	LastRead  string      `json:"last_read,omitempty"`
	Freshness []Freshness `json:"freshness"`
}

// MessageReply is the `messages get` reply.
type MessageReply struct {
	Message   Message     `json:"message"`
	Freshness []Freshness `json:"freshness"`
}
