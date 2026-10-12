package wire

import (
	"fmt"
	"net/url"
	"strconv"

	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/slackref"
)

// Message read routes; every one acts for the X-Slack-CLI-Login login.
const (
	PathMessagesHistory = "/v1/messages/history" // HistoryQuery
	PathMessageGet      = "/v1/messages/get"     // ?conversation=&ts=
	PathThreadReplies   = "/v1/threads/replies"  // RepliesQuery
	PathMessagesAround  = "/v1/messages/around"  // AroundQuery
)

// Cursor commands.
const (
	CommandConversationsList      = "conversations list"
	CommandMembersList            = "members list"
	CommandMessagesHistory        = "messages history"
	CommandMessagesHistoryReplies = "messages history --replies"
	CommandThreadsReplies         = "threads replies"
)

// HistoryQuery selects top-level messages of one conversation, newest first;
// Replies adds thread replies by their own ts. Since and Until are inclusive
// Slack timestamps. Contains is a literal, case-insensitive text filter.
// Full asks for the full record (--full).
type HistoryQuery struct {
	Reference    slackref.Identity
	Conversation string
	Since        string
	Until        string
	Contains     string
	Limit        int
	Cursor       string
	Full         bool
	Replies      bool
}

// Values encodes q as query parameters.
func (q HistoryQuery) Values() url.Values {
	v := url.Values{"conversation": {q.Conversation}}
	setNonEmpty(v, "since", q.Since)
	setNonEmpty(v, "until", q.Until)
	setNonEmpty(v, "contains", q.Contains)
	setLimit(v, q.Limit)
	setNonEmpty(v, "cursor", q.Cursor)
	setFull(v, q.Full)
	setReference(v, q.Reference)
	if q.Replies {
		v.Set("replies", "true")
	}
	return v
}

// ParseHistoryQuery decodes Values; a bad value is a usage failure.
func ParseHistoryQuery(v url.Values) (HistoryQuery, error) {
	q := HistoryQuery{Since: v.Get("since"), Until: v.Get("until"), Cursor: v.Get("cursor")}
	q.Reference = parseReference(v)
	var err error
	if q.Conversation, err = required(v, "conversation", CommandMessagesHistory); err != nil {
		return q, err
	}
	if q.Contains, err = parseContains(v, CommandMessagesHistory); err != nil {
		return q, err
	}
	if q.Full, err = parseFull(v); err != nil {
		return q, err
	}
	replies, err := parseBool(v, "replies")
	if err != nil {
		return q, err
	}
	q.Replies = replies != nil && *replies
	q.Limit, err = parseLimit(v, DefaultHistoryLimit)
	return q, err
}

// Around window bounds: messages on each side of the anchor.
const (
	DefaultAroundCount = 5
	MaxAroundCount     = 100
)

// AroundQuery selects the message at TS and up to Before older and After
// newer neighbours in its container.
type AroundQuery struct {
	Reference    slackref.Identity
	Conversation string
	TS           string
	Before       int
	After        int
	Full         bool
}

// Values encodes q as query parameters.
func (q AroundQuery) Values() url.Values {
	v := url.Values{
		"conversation": {q.Conversation}, "ts": {q.TS},
		"before": {strconv.Itoa(q.Before)}, "after": {strconv.Itoa(q.After)},
	}
	setFull(v, q.Full)
	setReference(v, q.Reference)
	return v
}

// ParseAroundQuery decodes Values; a bad value is a usage failure.
func ParseAroundQuery(v url.Values) (AroundQuery, error) {
	q := AroundQuery{}
	q.Reference = parseReference(v)
	var err error
	if q.Conversation, err = required(v, "conversation", CommandMessagesAround); err != nil {
		return q, err
	}
	if q.TS, err = required(v, "ts", CommandMessagesAround); err != nil {
		return q, err
	}
	if q.Full, err = parseFull(v); err != nil {
		return q, err
	}
	if q.Before, err = parseAroundCount(v, "before"); err != nil {
		return q, err
	}
	q.After, err = parseAroundCount(v, "after")
	return q, err
}

// CommandMessagesAround names the command in usage next steps.
const CommandMessagesAround = "messages around"

func parseAroundCount(v url.Values, key string) (int, error) {
	s := v.Get(key)
	if s == "" {
		return DefaultAroundCount, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 || n > MaxAroundCount {
		return 0, failure.New(failure.Usage, fmt.Sprintf("%s %q is out of bounds", key, s),
			fmt.Sprintf("pass --%s from 0 to %d", key, MaxAroundCount))
	}
	return n, nil
}

// Around containers.
const (
	ContainerThread   = "thread"    // the anchor is a reply; neighbours are its thread, parent included
	ContainerTopLevel = "top_level" // neighbours are the conversation's top-level messages, as messages history lists them
)

// AroundReply is the `messages around` reply: Items oldest first, the
// anchor among them; Before and After count the neighbours found.
type AroundReply struct {
	Container string      `json:"container"`
	ThreadTS  string      `json:"thread_ts,omitempty"` // set when Container is thread
	Before    int         `json:"before"`
	After     int         `json:"after"`
	Items     []Message   `json:"items"`
	Freshness []Freshness `json:"freshness,omitempty"`
}

// MessageQuery selects one message or reply.
type MessageQuery struct {
	Reference    slackref.Identity
	Conversation string
	TS           string
	Full         bool
}

// Values encodes q as query parameters.
func (q MessageQuery) Values() url.Values {
	v := url.Values{"conversation": {q.Conversation}, "ts": {q.TS}}
	setFull(v, q.Full)
	setReference(v, q.Reference)
	return v
}

// ParseMessageQuery decodes Values; a bad value is a usage failure.
func ParseMessageQuery(v url.Values) (MessageQuery, error) {
	q := MessageQuery{Conversation: v.Get("conversation"), TS: v.Get("ts")}
	q.Reference = parseReference(v)
	var err error
	q.Full, err = parseFull(v)
	return q, err
}

// RepliesQuery selects one thread: its parent, then replies oldest first.
type RepliesQuery struct {
	Reference    slackref.Identity
	Conversation string
	ThreadTS     string
	Limit        int
	Cursor       string
	Full         bool
}

// Values encodes q as query parameters.
func (q RepliesQuery) Values() url.Values {
	v := url.Values{"conversation": {q.Conversation}, "thread_ts": {q.ThreadTS}}
	setLimit(v, q.Limit)
	setNonEmpty(v, "cursor", q.Cursor)
	setFull(v, q.Full)
	setReference(v, q.Reference)
	return v
}

// ParseRepliesQuery decodes Values; a bad value is a usage failure.
func ParseRepliesQuery(v url.Values) (RepliesQuery, error) {
	q := RepliesQuery{Cursor: v.Get("cursor")}
	q.Reference = parseReference(v)
	var err error
	if q.Conversation, err = required(v, "conversation", CommandThreadsReplies); err != nil {
		return q, err
	}
	if q.ThreadTS, err = required(v, "thread_ts", CommandThreadsReplies); err != nil {
		return q, err
	}
	if q.Full, err = parseFull(v); err != nil {
		return q, err
	}
	q.Limit, err = parseLimit(v, DefaultRepliesLimit)
	return q, err
}

func setFull(v url.Values, full bool) {
	if full {
		v.Set("full", "true")
	}
}

func parseFull(v url.Values) (bool, error) {
	b, err := parseBool(v, "full")
	return b != nil && *b, err
}

// Message is one stored message, compact by default: reactions carry only
// name and count, files only id, name, mimetype, and size. Full (--full)
// adds the reaction members and the files' title and permalink.
type Message struct {
	Conversation string       `json:"conversation"`
	TS           string       `json:"ts"`
	Anchor       bool         `json:"anchor,omitempty"`    // messages around: the message asked for
	ThreadTS     string       `json:"thread_ts,omitempty"` // set on thread parents and replies
	ReplyCount   int          `json:"reply_count,omitempty"`
	LatestReply  string       `json:"latest_reply,omitempty"`
	Author       MemberRef    `json:"author"` // a user id, or a bot id (B...) for bot posts
	Subtype      string       `json:"subtype,omitempty"`
	Text         string       `json:"text"` // Slack mrkdwn as sent: <@U...>, <#C...|name>, <url|label>
	Deleted      bool         `json:"deleted,omitempty"`
	EditedTS     string       `json:"edited_ts,omitempty"`
	Mentions     []Mention    `json:"mentions,omitempty"`
	Links        []Link       `json:"links,omitempty"`
	Files        []File       `json:"files,omitempty"`
	Reactions    []Reaction   `json:"reactions,omitempty"`
	Attachments  []Attachment `json:"attachments,omitempty"`
	Permalink    string       `json:"permalink"`
}

// Attachment kinds.
const (
	AttachmentCard  = "card"  // a bot's or integration's card: title, text, fields
	AttachmentLink  = "link"  // Slack's unfurl of a URL in the message
	AttachmentQuote = "quote" // a quoted Slack message (a shared permalink)
	AttachmentApp   = "app"   // an app's unfurl of a URL
)

// Attachment is the content of one Slack attachment, without its layout:
// no colors, icons, images, or buttons.
type Attachment struct {
	Kind  string `json:"kind"`
	Title string `json:"title,omitempty"`
	URL   string `json:"url,omitempty"`  // the title's link, the unfurled URL, or the quoted message's permalink
	Text  string `json:"text,omitempty"` // Slack mrkdwn
	// Fields are the card's label/value pairs; a label may be empty when
	// the value carries it.
	Fields []AttachmentField `json:"fields,omitempty"`
	Footer string            `json:"footer,omitempty"` // the source line, when it is not the title again
	// Service names the site or app behind a link or app unfurl.
	Service string `json:"service,omitempty"`
	// Author, Conversation, and TS identify a quoted message; TS with
	// Conversation is input to messages get.
	Author       string `json:"author,omitempty"`
	Conversation string `json:"conversation,omitempty"`
	TS           string `json:"ts,omitempty"`
}

// AttachmentField is one label/value pair of a card.
type AttachmentField struct {
	Label string `json:"label,omitempty"`
	Value string `json:"value"`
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
// Title and Permalink come only with --full.
type File struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Mimetype  string `json:"mimetype,omitempty"`
	Size      int64  `json:"size"`
	Title     string `json:"title,omitempty"`
	Permalink string `json:"permalink,omitempty"`
}

// Reaction is one emoji on a message; Members (who added it) come only
// with --full.
type Reaction struct {
	Name    string   `json:"name"`
	Count   int      `json:"count"`
	Members []string `json:"members,omitempty"`
}

// MessageList is the messages list/history and threads replies reply.
type MessageList struct {
	Items      []Message `json:"items"`
	NextCursor string    `json:"next_cursor,omitempty"`
	// LastRead (threads replies) is the login's read marker in the thread;
	// absent when the archive has none.
	LastRead  string      `json:"last_read,omitempty"`
	Freshness []Freshness `json:"freshness,omitempty"`
}

// MessageReply is the `messages get` reply.
type MessageReply struct {
	Message   Message     `json:"message"`
	Freshness []Freshness `json:"freshness,omitempty"`
}
