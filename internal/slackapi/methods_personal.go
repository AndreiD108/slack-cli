package slackapi

import (
	"context"
	"encoding/json"
	"net/url"
	"strconv"
)

// SavedRef names a Later item: a message (ID = conversation, TS = message)
// or a reminder (ID = Slack's id, TS "").
type SavedRef struct {
	Type string
	ID   string
	TS   string
}

func (r SavedRef) values() url.Values {
	v := url.Values{"item_type": {r.Type}, "item_id": {r.ID}}
	setIf(v, "ts", r.TS)
	return v
}

// SavedItem is one Later item as saved.* returns it. Description is a
// reminder's text as rich-text blocks.
type SavedItem struct {
	ItemID        string          `json:"item_id"`
	ItemType      string          `json:"item_type"`
	TS            string          `json:"ts"`
	State         string          `json:"state"`
	TodoState     string          `json:"todo_state"`
	IsArchived    bool            `json:"is_archived"`
	DateCreated   int64           `json:"date_created"`
	DateDue       int64           `json:"date_due"`
	DateCompleted int64           `json:"date_completed"`
	DateUpdated   int64           `json:"date_updated"`
	Description   json.RawMessage `json:"description"`
	Raw           json.RawMessage `json:"-"`
}

// UnmarshalJSON keeps the item's raw JSON beside its fields.
func (s *SavedItem) UnmarshalJSON(b []byte) error {
	type plain SavedItem
	if err := json.Unmarshal(b, (*plain)(s)); err != nil {
		return err
	}
	s.Raw = append(json.RawMessage(nil), b...)
	return nil
}

// SavedFilters are the saved.list filters that together cover the whole
// Later list; without a filter Slack returns only open items.
var SavedFilters = []string{"saved", "completed", "archived"}

// SavedLimit is saved.list's page size; Slack fails the call above 50.
const SavedLimit = 50

// SavedPage is one saved.list page.
type SavedPage struct {
	Items            []SavedItem `json:"saved_items"`
	ResponseMetadata struct {
		NextCursor string `json:"next_cursor"`
	} `json:"response_metadata"`
}

// SavedList reads one page of the Later list under filter.
func (c *Client) SavedList(ctx context.Context, filter, cursor string) (*SavedPage, error) {
	v := url.Values{"filter": {filter}, "limit": {strconv.Itoa(SavedLimit)}, "include_tombstones": {"true"}}
	setIf(v, "cursor", cursor)
	var out SavedPage
	if _, err := c.callInto(ctx, "saved.list", v, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

type savedReply struct {
	Item SavedItem `json:"item"`
}

// SavedAdd sends saved.add once; due is Unix seconds, 0 for none.
func (c *Client) SavedAdd(ctx context.Context, r SavedRef, due int64) (SavedItem, error) {
	v := r.values()
	if due > 0 {
		v.Set("date_due", strconv.FormatInt(due, 10))
	}
	var out savedReply
	_, err := c.mutateInto(ctx, "saved.add", v, &out)
	return out.Item, err
}

// SavedUpdate sends saved.update once: mark is completed, uncompleted, or
// archived ("" keeps the state); due sets the due date when not nil (0
// clears it).
func (c *Client) SavedUpdate(ctx context.Context, r SavedRef, mark string, due *int64) (SavedItem, error) {
	v := r.values()
	setIf(v, "mark", mark)
	if due != nil {
		v.Set("date_due", strconv.FormatInt(*due, 10))
	}
	var out savedReply
	_, err := c.mutateInto(ctx, "saved.update", v, &out)
	return out.Item, err
}

// SavedDelete sends saved.delete once; Slack answers ok for an absent item.
func (c *Client) SavedDelete(ctx context.Context, r SavedRef) error {
	_, err := c.do(ctx, "saved.delete", Mutation, r.values())
	return err
}

// Reminder is reminders.add's reply. Slack files the reminder in Later as a
// reminder item with another id; reminders.* cannot read it back.
type Reminder struct {
	ID   string `json:"id"`
	Text string `json:"text"`
	Time int64  `json:"time"`
}

// AddReminder sends reminders.add once; at is Unix seconds.
func (c *Client) AddReminder(ctx context.Context, text string, at int64) (Reminder, error) {
	var out struct {
		Reminder Reminder `json:"reminder"`
	}
	_, err := c.mutateInto(ctx, "reminders.add", url.Values{"text": {text}, "time": {strconv.FormatInt(at, 10)}}, &out)
	return out.Reminder, err
}

// MarkConversation sends conversations.mark once: everything at or before
// ts is read, everything after unread.
func (c *Client) MarkConversation(ctx context.Context, channel, ts string) error {
	_, err := c.do(ctx, "conversations.mark", Mutation, url.Values{"channel": {channel}, "ts": {ts}})
	return err
}

// MarkThread sends subscriptions.thread.mark once. read marks through ts;
// unread sets the marker to just before ts.
func (c *Client) MarkThread(ctx context.Context, channel, threadTS, ts string, read bool) error {
	flag := "0"
	if read {
		flag = "1"
	}
	_, err := c.do(ctx, "subscriptions.thread.mark", Mutation,
		url.Values{"channel": {channel}, "thread_ts": {threadTS}, "ts": {ts}, "read": {flag}})
	return err
}

// ThreadMark is a thread parent's read state for the member.
type ThreadMark struct {
	LastRead   string `json:"last_read"`
	Subscribed bool   `json:"subscribed"`
}

// ThreadMarkOf reads a thread's read state from its parent message.
func (c *Client) ThreadMarkOf(ctx context.Context, channel, threadTS string) (ThreadMark, error) {
	var out struct {
		Messages []struct {
			TS string `json:"ts"`
			ThreadMark
		} `json:"messages"`
	}
	if _, err := c.callInto(ctx, "conversations.replies",
		url.Values{"channel": {channel}, "ts": {threadTS}, "limit": {"1"}}, &out); err != nil {
		return ThreadMark{}, err
	}
	for _, m := range out.Messages {
		if m.TS == threadTS {
			return m.ThreadMark, nil
		}
	}
	return ThreadMark{}, nil
}

// ThreadView is one subscribed thread of subscriptions.thread.getView.
type ThreadView struct {
	Root struct {
		Channel     string `json:"channel"`
		ThreadTS    string `json:"thread_ts"`
		ReplyCount  int    `json:"reply_count"`
		LatestReply string `json:"latest_reply"`
		ThreadMark
	} `json:"root_msg"`
}

// ThreadsViewPage is one page of subscribed threads, newest reply first.
type ThreadsViewPage struct {
	Threads []ThreadView `json:"threads"`
	HasMore bool         `json:"has_more"`
}

// ThreadsView reads one page of the member's subscribed threads with their
// reply state and read markers, newest reply first. before is the
// latest_reply the page starts strictly below; "" starts at the newest.
// limit 0 takes Slack's default.
func (c *Client) ThreadsView(ctx context.Context, before string, limit int) (*ThreadsViewPage, error) {
	v := url.Values{}
	setIf(v, "current_ts", before)
	if limit > 0 {
		v.Set("limit", strconv.Itoa(limit))
	}
	var out ThreadsViewPage
	if _, err := c.callInto(ctx, "subscriptions.thread.getView", v, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ChannelSection is one sidebar section. Type is standard for the member's
// own sections.
type ChannelSection struct {
	ID          string  `json:"channel_section_id"`
	Name        string  `json:"name"`
	Type        string  `json:"type"`
	Emoji       string  `json:"emoji"`
	NextID      *string `json:"next_channel_section_id"`
	LastUpdated int64   `json:"last_updated"`
	// ChannelIDs is the first page of the section's conversations; Cursor is
	// set when more follow. Slack's count field is not reliable.
	ChannelIDs struct {
		IDs    []string `json:"channel_ids"`
		Cursor string   `json:"cursor"`
	} `json:"channel_ids_page"`
}

// Sections reads users.channelSections.list.
func (c *Client) Sections(ctx context.Context) ([]ChannelSection, error) {
	var out struct {
		Sections []ChannelSection `json:"channel_sections"`
	}
	if _, err := c.callInto(ctx, "users.channelSections.list", nil, &out); err != nil {
		return nil, err
	}
	return out.Sections, nil
}

// Section reads one section with users.channelSections.get.
func (c *Client) Section(ctx context.Context, id string) (ChannelSection, error) {
	var out struct {
		Section ChannelSection `json:"channel_section"`
	}
	_, err := c.callInto(ctx, "users.channelSections.get", url.Values{"channel_section_id": {id}}, &out)
	return out.Section, err
}

// CreateSection sends users.channelSections.create once; Slack places the
// new section last.
func (c *Client) CreateSection(ctx context.Context, name, emoji string) (string, error) {
	var out struct {
		ID string `json:"channel_section_id"`
	}
	_, err := c.mutateInto(ctx, "users.channelSections.create", url.Values{"name": {name}, "emoji": {emoji}}, &out)
	return out.ID, err
}

// SetSection sends users.channelSections.set once. Slack replaces all three
// fields: an empty name or emoji is stored empty, and next "" moves the
// section last.
func (c *Client) SetSection(ctx context.Context, id, name, emoji, next string) error {
	v := url.Values{"channel_section_id": {id}, "name": {name}, "emoji": {emoji}}
	setIf(v, "next_channel_section_id", next)
	_, err := c.do(ctx, "users.channelSections.set", Mutation, v)
	return err
}

// DeleteSection sends users.channelSections.delete once.
func (c *Client) DeleteSection(ctx context.Context, id string) error {
	_, err := c.do(ctx, "users.channelSections.delete", Mutation, url.Values{"channel_section_id": {id}})
	return err
}

// SectionChannels moves conversations into (insert) or out of (remove) one
// section with users.channelSections.channels.bulkUpdate, sent once.
func (c *Client) SectionChannels(ctx context.Context, section string, insert, remove []string) error {
	enc := func(ids []string) string {
		if len(ids) == 0 {
			return "[]"
		}
		b, _ := json.Marshal([]map[string]any{{"channel_section_id": section, "channel_ids": ids}})
		return string(b)
	}
	_, err := c.do(ctx, "users.channelSections.channels.bulkUpdate", Mutation,
		url.Values{"insert": {enc(insert)}, "remove": {enc(remove)}})
	return err
}
