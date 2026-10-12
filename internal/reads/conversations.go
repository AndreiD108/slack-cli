package reads

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/reads/resolve"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// Conversations answers `conversations list`.
func (r *Reader) Conversations(ctx context.Context, s Scope, q wire.ConversationsQuery) (wire.ConversationList, error) {
	cur, err := cursor(q.Cursor, wire.CommandConversationsList, "")
	if err != nil {
		return wire.ConversationList{}, err
	}
	f := store.ConversationFilter{
		Joined: q.Joined, Archived: q.Archived, NameContains: q.NameContains,
		AfterName: cur.After, AfterID: cur.ID, Limit: q.Limit + 1,
	}
	for _, k := range q.Kinds {
		f.Kinds = append(f.Kinds, store.Kind(k))
	}
	rows, err := r.Store.Conversations(ctx, s.TeamID, f)
	if err != nil {
		return wire.ConversationList{}, err
	}
	rows, more := page(rows, q.Limit)
	out := wire.ConversationList{}
	if out.Items, err = r.ConversationRecords(ctx, s, rows); err != nil {
		return wire.ConversationList{}, err
	}
	if out.Freshness, err = r.Present(ctx, s, s.directory(wire.ScopeConversations)); err != nil {
		return wire.ConversationList{}, err
	}
	if more {
		last := rows[len(rows)-1]
		out.NextCursor = wire.Cursor{
			Command: wire.CommandConversationsList, After: last.Name, ID: last.ID,
			Dir: wire.CursorNext,
		}.Encode()
	}
	return out, nil
}

// Conversation answers `conversations get`: the conversation and the
// freshness of the directory and of its history.
func (r *Reader) Conversation(ctx context.Context, s Scope, id string) (wire.ConversationReply, error) {
	c, err := r.conversation(ctx, s, id)
	if err != nil {
		return wire.ConversationReply{}, err
	}
	recs, err := r.ConversationRecords(ctx, s, []store.Conversation{c})
	if err != nil {
		return wire.ConversationReply{}, err
	}
	hist, err := r.ConversationFreshness(ctx, s, c)
	if err != nil {
		return wire.ConversationReply{}, err
	}
	last, err := r.lastRead(ctx, s, c.ID, "")
	if err != nil {
		return wire.ConversationReply{}, err
	}
	out := wire.ConversationReply{Conversation: recs[0], LastRead: last}
	out.Freshness, err = r.Present(ctx, s, s.directory(wire.ScopeConversations), hist, s.directory(wire.ScopeReadMarkers))
	return out, err
}

// ResolveConversation answers `conversations resolve`: every exact match,
// or not_found.
func (r *Reader) ResolveConversation(ctx context.Context, s Scope, query string) (wire.ConversationMatches, error) {
	matches, err := resolve.Conversations(ctx, r.Store, s.TeamID, query)
	if err != nil {
		return wire.ConversationMatches{}, err
	}
	if len(matches) == 0 {
		return wire.ConversationMatches{}, noConversation(query)
	}
	convs := make([]store.Conversation, len(matches))
	for i, m := range matches {
		convs[i] = m.Conversation
	}
	recs, err := r.ConversationRecords(ctx, s, convs)
	if err != nil {
		return wire.ConversationMatches{}, err
	}
	out := wire.ConversationMatches{Query: query}
	for i, rec := range recs {
		out.Matches = append(out.Matches, wire.ConversationMatch{Conversation: rec, MatchedOn: matches[i].On})
	}
	out.Freshness, err = r.Present(ctx, s, s.directory(wire.ScopeConversations))
	return out, err
}

// OneConversation resolves query to exactly one stored conversation; more
// than one match is a usage failure listing the ids to choose from.
func (r *Reader) OneConversation(ctx context.Context, s Scope, query string) (store.Conversation, error) {
	matches, err := resolve.Conversations(ctx, r.Store, s.TeamID, query)
	if err != nil {
		return store.Conversation{}, err
	}
	switch len(matches) {
	case 0:
		return store.Conversation{}, noConversation(query)
	case 1:
		return matches[0].Conversation, nil
	}
	ids := make([]string, len(matches))
	for i, m := range matches {
		ids[i] = m.Conversation.ID
	}
	return store.Conversation{}, failure.New(failure.Usage,
		fmt.Sprintf("%q names %d conversations", query, len(matches)),
		fmt.Sprintf("pass one id instead; `slack-cli conversations resolve %s` shows each candidate", query)).
		WithDetails(map[string]any{"candidates": ids})
}

func noConversation(query string) error {
	next := fmt.Sprintf("run `slack-cli conversations list --name-contains %s` to see similar names", strings.TrimLeft(query, "#@"))
	if strings.HasPrefix(query, "@") {
		next = fmt.Sprintf("run `slack-cli members resolve %s`; a member without a DM here has no stored direct conversation", query)
	}
	return failure.New(failure.NotFound, fmt.Sprintf("no conversation in the archive is named %q", query), next)
}

// ConversationRecords maps rows to wire records, naming DM and group DM members.
func (r *Reader) ConversationRecords(ctx context.Context, s Scope, rows []store.Conversation) ([]wire.Conversation, error) {
	var dms []string
	for _, c := range rows {
		if c.Kind == store.KindDM || c.Kind == store.KindGroupDM {
			dms = append(dms, c.ID)
		}
	}
	members, err := r.Store.ConversationMembers(ctx, s.TeamID, dms)
	if err != nil {
		return nil, err
	}
	var ids, handles []string
	for _, c := range rows {
		if c.Kind == store.KindGroupDM && len(members[c.ID]) == 0 {
			handles = append(handles, groupHandles(c.Name)...)
		}
		ids = append(ids, members[c.ID]...)
		if c.DMUserID != "" {
			ids = append(ids, c.DMUserID)
		}
	}
	names, err := r.memberNames(ctx, s, ids, handles)
	if err != nil {
		return nil, err
	}
	out := make([]wire.Conversation, 0, len(rows))
	for _, c := range rows {
		rec := wire.Conversation{
			ID: c.ID, Name: c.Name, Kind: string(c.Kind), Joined: c.Joined, Archived: c.Archived,
			Topic: c.Topic, Purpose: c.Purpose, External: c.ExtShared, Created: unix(c.Created),
			MemberCount: memberCount(c.Raw), Monitoring: c.Monitored(),
		}
		if c.Monitoring != store.MonitoringAuto {
			rec.MonitoringOverride = string(c.Monitoring)
		}
		switch c.Kind {
		case store.KindDM:
			rec.Name = ""
			seen := map[string]bool{}
			for _, id := range append([]string{c.DMUserID}, members[c.ID]...) {
				if id != "" && !seen[id] {
					seen[id] = true
					rec.Members = append(rec.Members, names.ref(id))
				}
			}
		case store.KindGroupDM:
			for _, id := range members[c.ID] {
				rec.Members = append(rec.Members, names.ref(id))
			}
			if len(members[c.ID]) > 0 {
				break
			}
			for _, h := range groupHandles(c.Name) {
				if id, ok := names.byHandle[h]; ok {
					rec.Members = append(rec.Members, names.ref(id))
				} else {
					rec.Members = append(rec.Members, wire.MemberRef{Name: h})
				}
			}
		}
		out = append(out, rec)
	}
	return out, nil
}

// groupHandles reads member handles from a group DM name such as
// "mpdm-alice--bob--carol-1", until sync stores the group's members. Names
// keep the handles members had when the group was created.
func groupHandles(name string) []string {
	rest, ok := strings.CutPrefix(name, "mpdm-")
	if !ok {
		return nil
	}
	if i := strings.LastIndex(rest, "-"); i > 0 && !strings.HasSuffix(rest[:i], "-") {
		rest = rest[:i]
	}
	return strings.Split(rest, "--")
}

func memberCount(raw json.RawMessage) *int {
	var v struct {
		NumMembers *int `json:"num_members"`
	}
	_ = json.Unmarshal(raw, &v)
	return v.NumMembers
}
