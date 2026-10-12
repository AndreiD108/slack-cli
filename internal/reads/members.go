package reads

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/reads/resolve"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// Members answers `members list`.
func (r *Reader) Members(ctx context.Context, s Scope, q wire.MembersQuery) (wire.MemberList, error) {
	cur, err := cursor(q.Cursor, wire.CommandMembersList, "")
	if err != nil {
		return wire.MemberList{}, err
	}
	rows, err := r.Store.Users(ctx, s.TeamID, store.UserFilter{
		NameContains: q.NameContains, Deleted: q.Deleted, Bot: q.Bot,
		AfterName: cur.After, AfterID: cur.ID, Limit: q.Limit + 1,
	})
	if err != nil {
		return wire.MemberList{}, err
	}
	rows, more := page(rows, q.Limit)
	out := wire.MemberList{Items: make([]wire.Member, 0, len(rows))}
	for _, u := range rows {
		out.Items = append(out.Items, member(u))
	}
	if more {
		last := rows[len(rows)-1]
		out.NextCursor = wire.Cursor{Command: wire.CommandMembersList, After: last.Name, ID: last.ID, Dir: wire.CursorNext}.Encode()
	}
	out.Freshness, err = r.Present(ctx, s, s.directory(wire.ScopeMembers))
	return out, err
}

// Member answers `members get`.
func (r *Reader) Member(ctx context.Context, s Scope, id string) (wire.MemberReply, error) {
	u, err := r.Store.User(ctx, s.TeamID, id)
	if errors.Is(err, store.ErrNotFound) {
		return wire.MemberReply{}, failure.New(failure.NotFound, fmt.Sprintf("member %q is not in the archive", id),
			fmt.Sprintf("run `slack-cli members resolve %s` to find a member id by handle, name, or email", id))
	}
	if err != nil {
		return wire.MemberReply{}, err
	}
	out := wire.MemberReply{Member: member(u)}
	out.Freshness, err = r.Present(ctx, s, s.directory(wire.ScopeMembers))
	return out, err
}

// ResolveMember answers `members resolve`: every exact match, or not_found.
func (r *Reader) ResolveMember(ctx context.Context, s Scope, query string) (wire.MemberMatches, error) {
	matches, err := resolve.Members(ctx, r.Store, s.TeamID, query)
	if err != nil {
		return wire.MemberMatches{}, err
	}
	if len(matches) == 0 {
		return wire.MemberMatches{}, noMember(query)
	}
	out := wire.MemberMatches{Query: query}
	for _, m := range matches {
		out.Matches = append(out.Matches, wire.MemberMatch{Member: member(m.User), MatchedOn: m.On})
	}
	out.Freshness, err = r.Present(ctx, s, s.directory(wire.ScopeMembers))
	return out, err
}

// OneMember resolves query to exactly one stored member; more than one match
// is a usage failure listing the ids to choose from.
func (r *Reader) OneMember(ctx context.Context, s Scope, query string) (store.User, error) {
	matches, err := resolve.Members(ctx, r.Store, s.TeamID, query)
	if err != nil {
		return store.User{}, err
	}
	switch len(matches) {
	case 0:
		return store.User{}, noMember(query)
	case 1:
		return matches[0].User, nil
	}
	ids := make([]string, len(matches))
	for i, m := range matches {
		ids[i] = m.User.ID
	}
	return store.User{}, failure.New(failure.Usage,
		fmt.Sprintf("%q names %d members", query, len(matches)),
		fmt.Sprintf("pass one id instead; `slack-cli members resolve %s` shows each candidate", query)).
		WithDetails(map[string]any{"candidates": ids})
}

func noMember(query string) error {
	return failure.New(failure.NotFound,
		fmt.Sprintf("no member in the archive has the handle, display name, real name, or email %q", query),
		fmt.Sprintf("run `slack-cli members list --name-contains %s` to see similar names", strings.TrimPrefix(query, "@")))
}

func member(u store.User) wire.Member {
	p := resolve.ProfileOf(u)
	return wire.Member{
		ID: u.ID, Handle: u.Name, DisplayName: u.DisplayName, RealName: u.RealName,
		Email: p.Email, Title: p.Title, Timezone: p.Timezone, Deleted: u.Deleted, Bot: u.Bot,
	}
}

// names maps member ids to the name records show.
type names struct {
	byID     map[string]store.User
	byHandle map[string]string
}

func (n names) ref(id string) wire.MemberRef {
	ref := wire.MemberRef{ID: id}
	if u, ok := n.byID[id]; ok {
		ref.Name = displayName(u)
	}
	return ref
}

// memberNames loads the users among ids and handles.
func (r *Reader) memberNames(ctx context.Context, s Scope, ids, handles []string) (names, error) {
	n := names{byID: map[string]store.User{}, byHandle: map[string]string{}}
	for _, f := range []store.UserFilter{{IDs: ids}, {Handles: handles}} {
		if len(f.IDs) == 0 && len(f.Handles) == 0 {
			continue
		}
		users, err := r.Store.Users(ctx, s.TeamID, f)
		if err != nil {
			return n, err
		}
		for _, u := range users {
			n.byID[u.ID] = u
			n.byHandle[u.Name] = u.ID
		}
	}
	return n, nil
}

func displayName(u store.User) string {
	for _, v := range []string{u.DisplayName, u.RealName, u.Name} {
		if v != "" {
			return v
		}
	}
	return ""
}
