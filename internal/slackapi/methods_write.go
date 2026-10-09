package slackapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// PostParams are a chat.postMessage or chat.update payload. Blocks is Slack
// blocks JSON, sent as given.
type PostParams struct {
	Channel   string
	Text      string
	Blocks    json.RawMessage
	ThreadTS  string // reply in this thread; post only
	Broadcast bool   // also send a reply to the channel; post only
}

func (p PostParams) values() url.Values {
	v := url.Values{"channel": {p.Channel}}
	setIf(v, "text", p.Text)
	if len(p.Blocks) > 0 {
		v.Set("blocks", string(p.Blocks))
	}
	setIf(v, "thread_ts", p.ThreadTS)
	if p.Broadcast {
		v.Set("reply_broadcast", "true")
	}
	return v
}

// Posted is the reply to chat.postMessage and chat.update.
type Posted struct {
	Channel string `json:"channel"`
	TS      string `json:"ts"`
}

// PostMessage sends chat.postMessage once.
func (c *Client) PostMessage(ctx context.Context, p PostParams) (Posted, error) {
	var out Posted
	_, err := c.mutateInto(ctx, "chat.postMessage", p.values(), &out)
	return out, err
}

// UpdateMessage sends chat.update once for the message at ts.
func (c *Client) UpdateMessage(ctx context.Context, ts string, p PostParams) (Posted, error) {
	v := url.Values{"channel": {p.Channel}, "ts": {ts}, "text": {p.Text}}
	if len(p.Blocks) > 0 {
		v.Set("blocks", string(p.Blocks))
	}
	var out Posted
	_, err := c.mutateInto(ctx, "chat.update", v, &out)
	return out, err
}

// DeleteMessage sends chat.delete once.
func (c *Client) DeleteMessage(ctx context.Context, channel, ts string) error {
	_, err := c.do(ctx, "chat.delete", Mutation, url.Values{"channel": {channel}, "ts": {ts}})
	return err
}

// AddReaction sends reactions.add once.
func (c *Client) AddReaction(ctx context.Context, channel, ts, name string) error {
	_, err := c.do(ctx, "reactions.add", Mutation, url.Values{"channel": {channel}, "timestamp": {ts}, "name": {name}})
	return err
}

// RemoveReaction sends reactions.remove once.
func (c *Client) RemoveReaction(ctx context.Context, channel, ts, name string) error {
	_, err := c.do(ctx, "reactions.remove", Mutation, url.Values{"channel": {channel}, "timestamp": {ts}, "name": {name}})
	return err
}

// Reaction is one emoji on a message with every reacting member.
type Reaction struct {
	Name  string   `json:"name"`
	Count int      `json:"count"`
	Users []string `json:"users"`
}

// Reactions reads the reactions on one message with full member lists.
func (c *Client) Reactions(ctx context.Context, channel, ts string) ([]Reaction, error) {
	var out struct {
		Message struct {
			Reactions []Reaction `json:"reactions"`
		} `json:"message"`
	}
	_, err := c.callInto(ctx, "reactions.get", url.Values{"channel": {channel}, "timestamp": {ts}, "full": {"true"}}, &out)
	return out.Message.Reactions, err
}

// OpenConversation sends conversations.open once for members (ids, not
// including the caller): one opens a DM, several a group DM.
func (c *Client) OpenConversation(ctx context.Context, members []string) (Conversation, error) {
	var out struct {
		Channel Conversation `json:"channel"`
	}
	_, err := c.mutateInto(ctx, "conversations.open", url.Values{"users": {strings.Join(members, ",")}, "return_im": {"true"}}, &out)
	return out.Channel, err
}

// JoinConversation sends conversations.join once; already is true when
// the login was a member before.
func (c *Client) JoinConversation(ctx context.Context, channel string) (conv Conversation, already bool, err error) {
	var out struct {
		Channel  Conversation `json:"channel"`
		Warning  string       `json:"warning"`
		Metadata struct {
			Warnings []string `json:"warnings"`
		} `json:"response_metadata"`
	}
	if _, err := c.mutateInto(ctx, "conversations.join", url.Values{"channel": {channel}}, &out); err != nil {
		return Conversation{}, false, err
	}
	already = strings.Contains(out.Warning, "already_in_channel") || slices.Contains(out.Metadata.Warnings, "already_in_channel")
	return out.Channel, already, nil
}

// LeaveConversation sends conversations.leave once; notMember is true when
// the login was not a member.
func (c *Client) LeaveConversation(ctx context.Context, channel string) (notMember bool, err error) {
	var out struct {
		NotInChannel bool `json:"not_in_channel"`
	}
	_, err = c.mutateInto(ctx, "conversations.leave", url.Values{"channel": {channel}}, &out)
	if se, ok := errors.AsType[*SlackError](err); ok && se.Code == "not_in_channel" {
		return true, nil
	}
	return out.NotInChannel, err
}

// ConversationInfo reads one conversation, with is_member for channels.
func (c *Client) ConversationInfo(ctx context.Context, channel string) (Conversation, error) {
	var out struct {
		Channel Conversation `json:"channel"`
	}
	_, err := c.callInto(ctx, "conversations.info", url.Values{"channel": {channel}}, &out)
	return out.Channel, err
}

// mutateInto sends a mutation once and decodes its ok:true reply into out. A
// reply that does not decode is ambiguous: Slack answered ok, so the change
// may have applied.
func (c *Client) mutateInto(ctx context.Context, method string, params url.Values, out any) (json.RawMessage, error) {
	raw, err := c.do(ctx, method, Mutation, params)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return nil, &AmbiguousError{Method: method, Status: http.StatusOK, Err: stripJSONDetail(err)}
	}
	return raw, nil
}
