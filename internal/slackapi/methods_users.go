package slackapi

import (
	"context"
	"encoding/json"
	"iter"
	"net/url"
	"strconv"
)

// User is a workspace member.
type User struct {
	ID        string          `json:"id"`
	TeamID    string          `json:"team_id"`
	Name      string          `json:"name"`
	RealName  string          `json:"real_name"`
	Deleted   bool            `json:"deleted"`
	IsBot     bool            `json:"is_bot"`
	IsAppUser bool            `json:"is_app_user"`
	Updated   int64           `json:"updated"`
	Profile   Profile         `json:"profile"`
	Raw       json.RawMessage `json:"-"`
}

// Profile is the part of a user's profile the client models.
type Profile struct {
	DisplayName string `json:"display_name"`
	RealName    string `json:"real_name"`
}

// UnmarshalJSON keeps the raw object in Raw.
func (u *User) UnmarshalJSON(b []byte) error {
	type plain User
	return withRaw(b, (*plain)(u), &u.Raw)
}

// UsersPage is one users.list page.
type UsersPage struct {
	Members  []User           `json:"members"`
	Metadata ResponseMetadata `json:"response_metadata"`
	Raw      json.RawMessage  `json:"-"`
}

// UsersList fetches one users.list page; limit 0 means ListLimit.
func (c *Client) UsersList(ctx context.Context, limit int, cursor string) (*UsersPage, error) {
	v := url.Values{}
	v.Set("limit", strconv.Itoa(orDefault(limit, ListLimit)))
	setIf(v, "cursor", cursor)
	var page UsersPage
	raw, err := c.callInto(ctx, "users.list", v, &page)
	if err != nil {
		return nil, err
	}
	page.Raw = raw
	return &page, nil
}

// UsersListPages walks users.list from cursor.
func (c *Client) UsersListPages(ctx context.Context, limit int, cursor string) iter.Seq2[*UsersPage, error] {
	return Pages(ctx, cursor, func(ctx context.Context, cursor string) (*UsersPage, string, error) {
		page, err := c.UsersList(ctx, limit, cursor)
		if err != nil {
			return nil, "", err
		}
		return page, page.Metadata.NextCursor, nil
	})
}

// UsersInfo fetches one user.
func (c *Client) UsersInfo(ctx context.Context, id string) (*User, error) {
	var reply struct {
		User User `json:"user"`
	}
	if _, err := c.callInto(ctx, "users.info", url.Values{"user": {id}}, &reply); err != nil {
		return nil, err
	}
	return &reply.User, nil
}
