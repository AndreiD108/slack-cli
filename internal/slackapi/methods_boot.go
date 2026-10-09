package slackapi

import (
	"context"
	"encoding/json"
)

// AuthTest is the auth.test reply: who the session is and where.
type AuthTest struct {
	URL                 string          `json:"url"`
	Team                string          `json:"team"`
	User                string          `json:"user"`
	TeamID              string          `json:"team_id"`
	UserID              string          `json:"user_id"`
	EnterpriseID        string          `json:"enterprise_id"`
	IsEnterpriseInstall bool            `json:"is_enterprise_install"`
	Raw                 json.RawMessage `json:"-"`
}

// AuthTest validates the session.
func (c *Client) AuthTest(ctx context.Context) (*AuthTest, error) {
	var out AuthTest
	raw, err := c.callInto(ctx, "auth.test", nil, &out)
	if err != nil {
		return nil, err
	}
	out.Raw = raw
	return &out, nil
}

// Team is the workspace as client.userBoot describes it.
type Team struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Domain string `json:"domain"`
	URL    string `json:"url"`
	Plan   string `json:"plan"` // "std" on a paid or trial workspace
}

// UserBoot is the client.userBoot bootstrap. Channels is partial: the
// conversations Slack's web client shows first, not the full list.
type UserBoot struct {
	Self     User            `json:"self"`
	Team     Team            `json:"team"`
	Channels []Conversation  `json:"channels"`
	IMs      []Conversation  `json:"ims"`
	Raw      json.RawMessage `json:"-"`
}

// UserBoot fetches the workspace bootstrap.
func (c *Client) UserBoot(ctx context.Context) (*UserBoot, error) {
	var out UserBoot
	raw, err := c.callInto(ctx, "client.userBoot", nil, &out)
	if err != nil {
		return nil, err
	}
	out.Raw = raw
	return &out, nil
}

// ConversationCount is one conversation's unread state.
type ConversationCount struct {
	ID             string `json:"id"`
	LastRead       string `json:"last_read"`
	Latest         string `json:"latest"`
	Updated        string `json:"updated"`
	HasUnreads     bool   `json:"has_unreads"`
	MentionCount   int    `json:"mention_count"`
	HistoryInvalid string `json:"history_invalid"`
}

// ThreadCount is the aggregate thread unread state.
type ThreadCount struct {
	HasUnreads   bool `json:"has_unreads"`
	MentionCount int  `json:"mention_count"`
}

// Counts is the client.counts snapshot.
type Counts struct {
	Channels []ConversationCount `json:"channels"`
	MPIMs    []ConversationCount `json:"mpims"`
	IMs      []ConversationCount `json:"ims"`
	Threads  ThreadCount         `json:"threads"`
	Raw      json.RawMessage     `json:"-"`
}

// Counts fetches unread and latest-message state for every conversation.
func (c *Client) Counts(ctx context.Context) (*Counts, error) {
	var out Counts
	raw, err := c.callInto(ctx, "client.counts", nil, &out)
	if err != nil {
		return nil, err
	}
	out.Raw = raw
	return &out, nil
}
