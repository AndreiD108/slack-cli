package reads

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// ListMessages answers messages list without the search index or tier policy.
func (r *Reader) ListMessages(ctx context.Context, s Scope, q wire.MessagesQuery) (wire.MessageList, error) {
	out := wire.MessageList{Items: []wire.Message{}}
	users, err := r.messageAuthors(ctx, s, q.Users)
	if err != nil {
		return out, err
	}
	q.Users, q.Types = uniqueSorted(users), uniqueSorted(q.Types)
	fence := enumerationScope(s, q)
	cur, err := cursor(q.Cursor, wire.CommandMessagesList, fence)
	if err != nil {
		return out, err
	}
	if q.Cursor != "" && (cur.Dir != wire.CursorOlder || cur.After == "" || cur.ID == "") {
		return out, failure.New(failure.Usage, "--cursor is not a cursor slack-cli issued", "rerun `slack-cli messages list` without --cursor")
	}
	kinds := make([]store.Kind, len(q.Types))
	for i, k := range q.Types {
		kinds[i] = store.Kind(k)
	}
	cs, err := r.Store.Conversations(ctx, s.TeamID, store.ConversationFilter{Kinds: kinds, Joined: q.Joined})
	if err != nil {
		return out, err
	}
	rows, err := r.Store.ListMessages(ctx, s.TeamID, store.MessageFilter{
		Users: q.Users, Kinds: kinds, Joined: q.Joined, Since: q.Since, Until: q.Until, Contains: q.Contains,
		BeforeTS: cur.After, BeforeConversation: cur.ID, Limit: q.Limit + 1,
	})
	if err != nil {
		return out, err
	}
	rows, more := page(rows, q.Limit)
	out, err = r.enumerationRecords(ctx, s, cs, rows, q.Full)
	if err != nil {
		return out, err
	}
	if more {
		last := rows[len(rows)-1]
		out.NextCursor = wire.Cursor{Command: wire.CommandMessagesList, Scope: fence, After: last.TS, ID: last.Conversation, Dir: wire.CursorOlder}.Encode()
	}
	return out, nil
}

func (r *Reader) enumerationRecords(ctx context.Context, s Scope, cs []store.Conversation, rows []store.Message, full bool) (wire.MessageList, error) {
	out := wire.MessageList{Items: []wire.Message{}}
	known := make(map[string]bool, len(cs))
	for _, c := range cs {
		known[c.ID] = true
	}
	// Sync may commit a new conversation or change membership between the
	// scope and message queries. Every returned row still needs freshness.
	for _, m := range rows {
		if known[m.Conversation] {
			continue
		}
		c, err := r.conversation(ctx, s, m.Conversation)
		if err != nil {
			return out, err
		}
		cs = append(cs, c)
		known[c.ID] = true
	}
	fresh, err := r.Freshness(ctx, s, cs)
	if err != nil {
		return out, err
	}
	groups := map[string][]store.Message{}
	var order []string
	for _, m := range rows {
		if _, ok := groups[m.Conversation]; !ok {
			order = append(order, m.Conversation)
		}
		groups[m.Conversation] = append(groups[m.Conversation], m)
	}
	var blocks []wire.Freshness
	records := map[string]map[string]wire.Message{}
	for _, id := range order {
		recs, err := r.MessageRecords(ctx, s, id, groups[id], full)
		if err != nil {
			return out, err
		}
		records[id] = map[string]wire.Message{}
		for _, m := range recs {
			records[id][m.TS] = m
		}
		blocks = append(blocks, fresh[id])
		pending, err := r.pendingThreads(ctx, s, id, groups[id])
		if err != nil {
			return out, err
		}
		for _, thread := range pending {
			blocks = append(blocks, wire.Freshness{Scope: wire.ScopeThread, Conversation: id, ThreadTS: thread, State: wire.FreshHydrating, RepliesPending: true})
		}
	}
	for _, m := range rows {
		out.Items = append(out.Items, records[m.Conversation][m.TS])
	}
	var others []wire.Freshness
	for _, c := range cs {
		if len(groups[c.ID]) == 0 && fresh[c.ID].State == wire.FreshHydrating {
			others = append(others, fresh[c.ID])
		}
	}
	if len(others) > 0 {
		blocks = append(blocks, SummarizeFreshness(others))
	}
	// The directory can still be incomplete when no conversation is known.
	if len(cs) == 0 {
		blocks = append(blocks, s.directory(wire.ScopeConversations))
	}
	out.Freshness, err = r.Present(ctx, s, blocks...)
	return out, err
}

var authorID = regexp.MustCompile(`^[UWB][A-Z0-9]+$`)

func (r *Reader) messageAuthors(ctx context.Context, s Scope, queries []string) ([]string, error) {
	var ids []string
	for _, query := range queries {
		query = strings.TrimPrefix(strings.TrimSpace(query), "@")
		if authorID.MatchString(query) {
			rows, err := r.Store.ListMessages(ctx, s.TeamID, store.MessageFilter{Users: []string{query}, Limit: 1})
			if err != nil {
				return nil, err
			}
			if len(rows) > 0 {
				ids = append(ids, query)
				continue
			}
		}
		u, err := r.OneMember(ctx, s, query)
		if err != nil {
			return nil, err
		}
		ids = append(ids, u.ID)
	}
	return ids, nil
}

func uniqueSorted(values []string) []string {
	values = slices.Clone(values)
	slices.Sort(values)
	return slices.Compact(values)
}

func enumerationScope(s Scope, q wire.MessagesQuery) string {
	q.Cursor, q.Limit, q.Full = "", 0, false
	b, _ := json.Marshal(struct {
		Login, Team, User, Order string
		Filters                  wire.MessagesQuery
	}{s.Login, s.TeamID, s.UserID, "ts_desc,conversation_desc", q})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
