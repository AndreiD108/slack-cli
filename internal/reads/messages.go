package reads

import (
	"context"
	"errors"
	"fmt"

	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// History answers `messages history`: top-level messages, newest first.
func (r *Reader) History(ctx context.Context, s Scope, q wire.HistoryQuery) (wire.MessageList, error) {
	c, err := r.conversation(ctx, s, q.Conversation)
	if err != nil {
		return wire.MessageList{}, err
	}
	cur, err := cursor(q.Cursor, wire.CommandMessagesHistory, c.ID)
	if err != nil {
		return wire.MessageList{}, err
	}
	rows, err := r.Store.History(ctx, s.TeamID, c.ID, store.HistoryFilter{
		Since: q.Since, Until: q.Until, Before: cur.After, Limit: q.Limit + 1,
	})
	if err != nil {
		return wire.MessageList{}, err
	}
	rows, more := page(rows, q.Limit)
	out := wire.MessageList{}
	if out.Items, err = r.MessageRecords(ctx, s, c.ID, rows, q.Full); err != nil {
		return wire.MessageList{}, err
	}
	if more {
		out.NextCursor = wire.Cursor{
			Command: wire.CommandMessagesHistory, Scope: c.ID, After: rows[len(rows)-1].TS,
			Dir: wire.CursorOlder,
		}.Encode()
	}
	f, err := r.ConversationFreshness(ctx, s, c)
	if err != nil {
		return wire.MessageList{}, err
	}
	out.Freshness = []wire.Freshness{f}
	return out, nil
}

// Message answers `messages get`: one message or reply; a deleted one is
// returned with deleted set and no content.
func (r *Reader) Message(ctx context.Context, s Scope, q wire.MessageQuery) (wire.MessageReply, error) {
	c, err := r.conversation(ctx, s, q.Conversation)
	if err != nil {
		return wire.MessageReply{}, err
	}
	m, err := r.message(ctx, s, c.ID, q.TS)
	if err != nil {
		return wire.MessageReply{}, err
	}
	recs, err := r.MessageRecords(ctx, s, c.ID, []store.Message{m}, q.Full)
	if err != nil {
		return wire.MessageReply{}, err
	}
	f, err := r.ConversationFreshness(ctx, s, c)
	if err != nil {
		return wire.MessageReply{}, err
	}
	return wire.MessageReply{Message: recs[0], Freshness: []wire.Freshness{f}}, nil
}

// Replies answers `threads replies`: the parent on the first page, then
// replies oldest first. A reply's ts selects its whole thread.
func (r *Reader) Replies(ctx context.Context, s Scope, q wire.RepliesQuery) (wire.MessageList, error) {
	c, err := r.conversation(ctx, s, q.Conversation)
	if err != nil {
		return wire.MessageList{}, err
	}
	parent, err := r.message(ctx, s, c.ID, q.ThreadTS)
	if err != nil {
		return wire.MessageList{}, err
	}
	if parent.ThreadTS != "" && parent.ThreadTS != parent.TS {
		if parent, err = r.message(ctx, s, c.ID, parent.ThreadTS); err != nil {
			return wire.MessageList{}, err
		}
	}
	scope := c.ID + "/" + parent.TS
	cur, err := cursor(q.Cursor, wire.CommandThreadsReplies, scope)
	if err != nil {
		return wire.MessageList{}, err
	}
	rows, err := r.Store.Replies(ctx, s.TeamID, c.ID, parent.TS, cur.After, q.Limit+1)
	if err != nil {
		return wire.MessageList{}, err
	}
	rows, more := page(rows, q.Limit)
	items := rows
	if cur.After == "" {
		items = append([]store.Message{parent}, rows...)
	}
	out := wire.MessageList{}
	if out.Items, err = r.MessageRecords(ctx, s, c.ID, items, q.Full); err != nil {
		return wire.MessageList{}, err
	}
	if more {
		out.NextCursor = wire.Cursor{
			Command: wire.CommandThreadsReplies, Scope: scope, After: rows[len(rows)-1].TS,
			Dir: wire.CursorNewer,
		}.Encode()
	}
	f, err := r.ConversationFreshness(ctx, s, c)
	if err != nil {
		return wire.MessageList{}, err
	}
	f.Scope, f.ThreadTS = wire.ScopeThread, parent.TS
	fetched, _, err := r.Store.Checkpoint(ctx, s.TeamID, c.ID, store.RepliesCheckpoint(parent.TS))
	if err != nil {
		return wire.MessageList{}, err
	}
	f.RepliesPending = parent.LatestReply != "" && store.CompareTS(parent.LatestReply, fetched) > 0
	if out.LastRead, err = r.lastRead(ctx, s, c.ID, parent.TS); err != nil {
		return wire.MessageList{}, err
	}
	out.Freshness = []wire.Freshness{f, s.directory(wire.ScopeReadMarkers)}
	return out, nil
}

func (r *Reader) message(ctx context.Context, s Scope, conversation, ts string) (store.Message, error) {
	m, err := r.Store.Message(ctx, s.TeamID, conversation, ts)
	if errors.Is(err, store.ErrNotFound) {
		return m, failure.New(failure.NotFound, fmt.Sprintf("message %s in %s is not in the archive", ts, conversation),
			fmt.Sprintf("run `slack-cli messages history %s` to see stored messages and their ts", conversation))
	}
	return m, err
}
