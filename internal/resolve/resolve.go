// Package resolve turns the names an agent types into stored identities.
// Matches are exact, and every candidate is returned: a name never picks one
// identity silently.
package resolve

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/AndreiD108/slack-cli/internal/store"
)

// Fields a member query can match.
const (
	OnID          = "id"
	OnHandle      = "handle"
	OnDisplayName = "display_name"
	OnRealName    = "real_name"
	OnEmail       = "email"
	OnName        = "name" // a conversation's name
	OnDM          = "dm"   // a DM with a member the query named
)

// Profile is the part of a stored user's raw Slack object reads expose.
type Profile struct {
	Email    string
	Title    string
	Timezone string
}

// ProfileOf decodes u's raw object; missing fields stay empty.
func ProfileOf(u store.User) Profile {
	var raw struct {
		TZ      string `json:"tz"`
		Profile struct {
			Email string `json:"email"`
			Title string `json:"title"`
		} `json:"profile"`
	}
	_ = json.Unmarshal(u.Raw, &raw)
	return Profile{Email: raw.Profile.Email, Title: raw.Profile.Title, Timezone: raw.TZ}
}

// MemberMatch is a user and the fields the query matched.
type MemberMatch struct {
	User store.User
	On   []string
}

// Members returns every user whose id, handle, display name, real name, or
// email equals query, ignoring case and one leading "@".
func Members(ctx context.Context, st *store.Store, team, query string) ([]MemberMatch, error) {
	q := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(query), "@"))
	if q == "" {
		return nil, nil
	}
	users, err := st.Users(ctx, team, store.UserFilter{})
	if err != nil {
		return nil, err
	}
	var out []MemberMatch
	for _, u := range users {
		var on []string
		if u.ID == q {
			on = append(on, OnID)
		}
		for _, f := range []struct{ on, value string }{
			{OnHandle, u.Name}, {OnDisplayName, u.DisplayName}, {OnRealName, u.RealName}, {OnEmail, ProfileOf(u).Email},
		} {
			if f.value != "" && strings.EqualFold(f.value, q) {
				on = append(on, f.on)
			}
		}
		if len(on) > 0 {
			out = append(out, MemberMatch{User: u, On: on})
		}
	}
	return out, nil
}

// ConversationMatch is a conversation and what the query matched: OnID,
// OnName, or OnDM.
type ConversationMatch struct {
	Conversation store.Conversation
	On           string
}

// Conversations returns every conversation query names exactly: "@member"
// is each DM with a member Members resolves; "#name" is a name; anything
// else is a conversation id or a name.
func Conversations(ctx context.Context, st *store.Store, team, query string) ([]ConversationMatch, error) {
	q := strings.TrimSpace(query)
	if member, ok := strings.CutPrefix(q, "@"); ok {
		return dms(ctx, st, team, member)
	}
	var out []ConversationMatch
	name, hash := strings.CutPrefix(q, "#")
	if !hash && q != "" {
		byID, err := st.Conversations(ctx, team, store.ConversationFilter{IDs: []string{q}})
		if err != nil {
			return nil, err
		}
		for _, c := range byID {
			out = append(out, ConversationMatch{Conversation: c, On: OnID})
		}
	}
	if name == "" {
		return out, nil
	}
	byName, err := st.Conversations(ctx, team, store.ConversationFilter{Name: name})
	if err != nil {
		return nil, err
	}
	for _, c := range byName {
		out = append(out, ConversationMatch{Conversation: c, On: OnName})
	}
	return out, nil
}

func dms(ctx context.Context, st *store.Store, team, member string) ([]ConversationMatch, error) {
	members, err := Members(ctx, st, team, member)
	if err != nil || len(members) == 0 {
		return nil, err
	}
	ids := make([]string, len(members))
	for i, m := range members {
		ids[i] = m.User.ID
	}
	convs, err := st.Conversations(ctx, team, store.ConversationFilter{Kinds: []store.Kind{store.KindDM}, DMUsers: ids})
	if err != nil {
		return nil, err
	}
	out := make([]ConversationMatch, len(convs))
	for i, c := range convs {
		out[i] = ConversationMatch{Conversation: c, On: OnDM}
	}
	return out, nil
}
