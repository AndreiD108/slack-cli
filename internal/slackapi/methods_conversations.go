package slackapi

import (
	"context"
	"encoding/json"
	"iter"
	"net/url"
	"strconv"
	"strings"
)

const (
	// HistoryLimit is the page size for history and replies. Slack accepted
	// 999, 1000, and 5000 from a session token without a warning; whether it
	// clamps a page below 999 is unverified, and paging follows next_cursor
	// either way.
	HistoryLimit = 999
	// ListLimit is the page size for conversations.list and users.list.
	ListLimit = 1000
)

// Conversation is a channel, private channel, IM, or MPIM.
type Conversation struct {
	ID            string          `json:"id"`
	Name          string          `json:"name"`
	User          string          `json:"user"` // IM peer
	IsChannel     bool            `json:"is_channel"`
	IsGroup       bool            `json:"is_group"`
	IsIM          bool            `json:"is_im"`
	IsMPIM        bool            `json:"is_mpim"`
	IsPrivate     bool            `json:"is_private"`
	IsArchived    bool            `json:"is_archived"`
	IsGeneral     bool            `json:"is_general"`
	IsMember      bool            `json:"is_member"` // absent on IMs and in client.userBoot
	IsExtShared   bool            `json:"is_ext_shared"`
	Topic         Text            `json:"topic"`
	Purpose       Text            `json:"purpose"`
	NumMembers    int             `json:"num_members"`
	Created       int64           `json:"created"`
	Updated       int64           `json:"updated"`
	ContextTeamID string          `json:"context_team_id"`
	Raw           json.RawMessage `json:"-"`
}

// Text is a conversation topic or purpose.
type Text struct {
	Value string `json:"value"`
}

// UnmarshalJSON keeps the raw object in Raw.
func (c *Conversation) UnmarshalJSON(b []byte) error {
	type plain Conversation
	return withRaw(b, (*plain)(c), &c.Raw)
}

// Message is one history or thread message.
type Message struct {
	Type        string          `json:"type"`
	Subtype     string          `json:"subtype"`
	TS          string          `json:"ts"`
	User        string          `json:"user"`
	BotID       string          `json:"bot_id"`
	Text        string          `json:"text"`
	ThreadTS    string          `json:"thread_ts"`
	ReplyCount  int             `json:"reply_count"`
	LatestReply string          `json:"latest_reply"`
	Edited      *Edited         `json:"edited"`
	Raw         json.RawMessage `json:"-"`
}

// Edited marks a message's last edit.
type Edited struct {
	User string `json:"user"`
	TS   string `json:"ts"`
}

// UnmarshalJSON keeps the raw object in Raw.
func (m *Message) UnmarshalJSON(b []byte) error {
	type plain Message
	return withRaw(b, (*plain)(m), &m.Raw)
}

// ConversationsParams select conversations.list results.
type ConversationsParams struct {
	Types           []string // public_channel, private_channel, mpim, im; empty means Slack's default
	ExcludeArchived bool
	Limit           int // default ListLimit
	Cursor          string
}

// ConversationsPage is one conversations.list page.
type ConversationsPage struct {
	Conversations []Conversation   `json:"channels"`
	Metadata      ResponseMetadata `json:"response_metadata"`
	Raw           json.RawMessage  `json:"-"`
}

// ConversationsList fetches one conversations.list page.
func (c *Client) ConversationsList(ctx context.Context, p ConversationsParams) (*ConversationsPage, error) {
	v := url.Values{}
	if len(p.Types) > 0 {
		v.Set("types", strings.Join(p.Types, ","))
	}
	v.Set("exclude_archived", strconv.FormatBool(p.ExcludeArchived))
	v.Set("limit", strconv.Itoa(orDefault(p.Limit, ListLimit)))
	setIf(v, "cursor", p.Cursor)
	var page ConversationsPage
	raw, err := c.callInto(ctx, "conversations.list", v, &page)
	if err != nil {
		return nil, err
	}
	page.Raw = raw
	return &page, nil
}

// ConversationsListPages walks conversations.list from p.Cursor.
func (c *Client) ConversationsListPages(ctx context.Context, p ConversationsParams) iter.Seq2[*ConversationsPage, error] {
	return Pages(ctx, p.Cursor, func(ctx context.Context, cursor string) (*ConversationsPage, string, error) {
		p.Cursor = cursor
		page, err := c.ConversationsList(ctx, p)
		if err != nil {
			return nil, "", err
		}
		return page, page.Metadata.NextCursor, nil
	})
}

// ConversationsMembers lists every member id of conversation id, all pages.
func (c *Client) ConversationsMembers(ctx context.Context, id string) ([]string, error) {
	type membersPage struct {
		Members  []string         `json:"members"`
		Metadata ResponseMetadata `json:"response_metadata"`
	}
	var out []string
	for page, err := range Pages(ctx, "", func(ctx context.Context, cursor string) (*membersPage, string, error) {
		v := url.Values{"channel": {id}, "limit": {strconv.Itoa(ListLimit)}}
		setIf(v, "cursor", cursor)
		var p membersPage
		if _, err := c.callInto(ctx, "conversations.members", v, &p); err != nil {
			return nil, "", err
		}
		return &p, p.Metadata.NextCursor, nil
	}) {
		if err != nil {
			return nil, err
		}
		out = append(out, page.Members...)
	}
	return out, nil
}

// HistoryParams select a conversations.history or conversations.replies
// window. TS is the thread parent and is used only by replies.
type HistoryParams struct {
	Channel   string
	TS        string
	Oldest    string
	Latest    string
	Inclusive bool
	Limit     int // default HistoryLimit
	Cursor    string
}

// MessagesPage is one history or replies page.
type MessagesPage struct {
	Messages []Message        `json:"messages"`
	HasMore  bool             `json:"has_more"`
	Metadata ResponseMetadata `json:"response_metadata"`
	Raw      json.RawMessage  `json:"-"`
}

func (p HistoryParams) values() url.Values {
	v := url.Values{}
	v.Set("channel", p.Channel)
	setIf(v, "ts", p.TS)
	setIf(v, "oldest", p.Oldest)
	setIf(v, "latest", p.Latest)
	if p.Inclusive {
		v.Set("inclusive", "true")
	}
	v.Set("limit", strconv.Itoa(orDefault(p.Limit, HistoryLimit)))
	setIf(v, "cursor", p.Cursor)
	return v
}

// History fetches one conversations.history page.
func (c *Client) History(ctx context.Context, p HistoryParams) (*MessagesPage, error) {
	p.TS = ""
	return c.messages(ctx, "conversations.history", p)
}

// Replies fetches one conversations.replies page for thread p.TS.
func (c *Client) Replies(ctx context.Context, p HistoryParams) (*MessagesPage, error) {
	return c.messages(ctx, "conversations.replies", p)
}

// HistoryPages walks conversations.history from p.Cursor.
func (c *Client) HistoryPages(ctx context.Context, p HistoryParams) iter.Seq2[*MessagesPage, error] {
	return c.messagePages(ctx, p, c.History)
}

// RepliesPages walks conversations.replies from p.Cursor.
func (c *Client) RepliesPages(ctx context.Context, p HistoryParams) iter.Seq2[*MessagesPage, error] {
	return c.messagePages(ctx, p, c.Replies)
}

func (c *Client) messages(ctx context.Context, method string, p HistoryParams) (*MessagesPage, error) {
	var page MessagesPage
	raw, err := c.callInto(ctx, method, p.values(), &page)
	if err != nil {
		return nil, err
	}
	page.Raw = raw
	return &page, nil
}

func (c *Client) messagePages(ctx context.Context, p HistoryParams, fetch func(context.Context, HistoryParams) (*MessagesPage, error)) iter.Seq2[*MessagesPage, error] {
	return Pages(ctx, p.Cursor, func(ctx context.Context, cursor string) (*MessagesPage, string, error) {
		p.Cursor = cursor
		page, err := fetch(ctx, p)
		if err != nil {
			return nil, "", err
		}
		return page, page.Metadata.NextCursor, nil
	})
}

func setIf(v url.Values, key, value string) {
	if value != "" {
		v.Set(key, value)
	}
}

func orDefault(n, def int) int {
	if n > 0 {
		return n
	}
	return def
}
