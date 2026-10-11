package slackapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
)

// Draft is Slack's native draft, including terminal records returned by info.
type Draft struct {
	ID              string          `json:"id"`
	UserID          string          `json:"user_id"`
	TeamID          string          `json:"team_id"`
	ClientMsgID     string          `json:"client_msg_id"`
	Version         string          `json:"last_updated_ts"`
	Created         int64           `json:"date_created"`
	Scheduled       int64           `json:"date_scheduled"`
	Stashed         int64           `json:"date_stashed,omitempty"`
	FromComposer    bool            `json:"is_from_composer"`
	Deleted         bool            `json:"is_deleted"`
	Sent            bool            `json:"is_sent"`
	Blocks          json.RawMessage `json:"blocks"`
	Destinations    json.RawMessage `json:"destinations"`
	FileIDs         []string        `json:"file_ids"`
	Attachments     json.RawMessage `json:"attachments,omitempty"`
	Unfurl          json.RawMessage `json:"unfurl,omitempty"`
	FilePermissions json.RawMessage `json:"file_permissions,omitempty"`
	Raw             json.RawMessage `json:"-"`
}

// UnmarshalJSON retains native metadata alongside the fields used by commands.
func (d *Draft) UnmarshalJSON(b []byte) error {
	type plain Draft
	if err := json.Unmarshal(b, (*plain)(d)); err != nil {
		return err
	}
	d.Raw = append(d.Raw[:0], b...)
	return nil
}

// DraftDestination is the addressed composer, optionally inside a thread.
type DraftDestination struct {
	Channel   string   `json:"channel_id,omitempty"`
	Users     []string `json:"user_ids,omitempty"`
	ThreadTS  string   `json:"thread_ts,omitempty"`
	Broadcast bool     `json:"broadcast,omitempty"`
}

// Destination reads the single native destination without changing its metadata.
func (d Draft) Destination() (DraftDestination, error) {
	var destinations []DraftDestination
	if err := json.Unmarshal(d.Destinations, &destinations); err != nil {
		return DraftDestination{}, err
	}
	if len(destinations) != 1 {
		return DraftDestination{}, fmt.Errorf("draft has %d destinations, expected one", len(destinations))
	}
	return destinations[0], nil
}

// Active reports whether the draft can still be read as an unpublished draft.
func (d Draft) Active() bool { return !d.Deleted && !d.Sent }

// DraftPage is one descending last_updated_ts page of active drafts.
type DraftPage struct {
	Drafts  []Draft      `json:"drafts"`
	Files   []FileObject `json:"files"`
	HasMore bool         `json:"has_more"`
}

// DraftReply includes the file metadata needed to render the draft.
type DraftReply struct {
	Draft Draft        `json:"draft"`
	Files []FileObject `json:"files"`
}

// Drafts lists active ordinary and scheduled drafts, after nextTS when set.
func (c *Client) Drafts(ctx context.Context, nextTS string, limit int) (DraftPage, error) {
	v := url.Values{"is_active": {"true"}, "limit": {strconv.Itoa(limit)}}
	setIf(v, "next_ts", nextTS)
	var out DraftPage
	_, err := c.callInto(ctx, "drafts.list", v, &out)
	return out, err
}

// DraftInfo reads a draft, including sent or deleted terminal state.
func (c *Client) DraftInfo(ctx context.Context, id string) (DraftReply, error) {
	var out DraftReply
	_, err := c.callInto(ctx, "drafts.info", url.Values{"draft_id": {id}}, &out)
	return out, err
}

var nativeDraftVersion = regexp.MustCompile(`^[0-9]+\.[0-9]{6}$`)

// DraftSuccessor is the least native timestamp after the expected revision.
// Slack rejects equal timestamps. Changing precision or using the wall clock
// bypasses conflicts; the six-digit successor cannot pass a newer revision.
func DraftSuccessor(version string) (string, error) {
	if !nativeDraftVersion.MatchString(version) {
		return "", fmt.Errorf("invalid native draft version")
	}
	n, err := strconv.ParseInt(version[:len(version)-7]+version[len(version)-6:], 10, 64)
	if err != nil || n <= 0 || n == int64(1<<63-1) {
		return "", fmt.Errorf("invalid native draft version")
	}
	n++
	return fmt.Sprintf("%d.%06d", n/1000000, n%1000000), nil
}

// CreateDraft creates one draft once. False FromComposer binds its destination;
// Slack refuses another attached draft rather than replacing it.
func (c *Client) CreateDraft(ctx context.Context, d Draft) (DraftReply, error) {
	v, err := draftParams(d)
	if err != nil {
		return DraftReply{}, err
	}
	var out DraftReply
	_, err = c.mutateInto(ctx, "drafts.create", v, &out)
	return out, err
}

// UpdateDraft changes the exact expected revision once.
func (c *Client) UpdateDraft(ctx context.Context, d Draft, expected string) (DraftReply, error) {
	version, err := DraftSuccessor(expected)
	if err != nil {
		return DraftReply{}, err
	}
	v, err := draftParams(d)
	if err != nil {
		return DraftReply{}, err
	}
	v.Set("draft_id", d.ID)
	v.Set("client_last_updated_ts", version)
	var out DraftReply
	_, err = c.mutateInto(ctx, "drafts.update", v, &out)
	return out, err
}

// DeleteDraft removes the exact expected revision once, without deleting files.
func (c *Client) DeleteDraft(ctx context.Context, id, expected string) error {
	version, err := DraftSuccessor(expected)
	if err != nil {
		return err
	}
	_, err = c.Call(ctx, "drafts.delete", Mutation, url.Values{"draft_id": {id}, "client_last_updated_ts": {version}})
	return err
}

func draftParams(d Draft) (url.Values, error) {
	var destinations []map[string]json.RawMessage
	if err := json.Unmarshal(d.Destinations, &destinations); err != nil {
		return nil, err
	}
	if len(destinations) != 1 {
		return nil, fmt.Errorf("draft needs exactly one destination")
	}
	// Slack returns both fields for open DMs, but refuses them together on writes.
	if channel := destinations[0]["channel_id"]; len(channel) > 0 && string(channel) != `""` && string(channel) != "null" {
		delete(destinations[0], "user_ids")
	}
	dest, err := json.Marshal(destinations)
	if err != nil {
		return nil, err
	}
	files := d.FileIDs
	if files == nil {
		files = []string{}
	}
	ids, err := json.Marshal(files)
	if err != nil {
		return nil, err
	}
	v := url.Values{"blocks": {string(d.Blocks)}, "destinations": {string(dest)}, "file_ids": {string(ids)}, "client_msg_id": {d.ClientMsgID}, "is_from_composer": {strconv.FormatBool(d.FromComposer)}, "date_scheduled": {strconv.FormatInt(d.Scheduled, 10)}, "date_stashed": {strconv.FormatInt(d.Stashed, 10)}}
	for key, value := range map[string]json.RawMessage{"attachments": d.Attachments, "unfurl": d.Unfurl, "file_permissions": d.FilePermissions} {
		if len(value) > 0 && string(value) != "null" {
			v.Set(key, string(value))
		}
	}
	return v, nil
}
