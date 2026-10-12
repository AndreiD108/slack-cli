package reads

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// History answers `messages history`: top-level messages, newest first;
// with Replies, thread replies too.
func (r *Reader) History(ctx context.Context, s Scope, q wire.HistoryQuery) (wire.MessageList, error) {
	if err := q.Reference.Validate(s.TeamID, s.Workspace); err != nil {
		return wire.MessageList{}, err
	}
	c, err := r.conversation(ctx, s, q.Conversation)
	if err != nil {
		return wire.MessageList{}, err
	}
	command := wire.CommandMessagesHistory
	if q.Replies {
		command = wire.CommandMessagesHistoryReplies
	}
	scope := c.ID
	if q.Contains != "" {
		sum := sha256.Sum256([]byte(q.Contains))
		scope += "/contains:" + hex.EncodeToString(sum[:8])
	}
	cur, err := cursor(q.Cursor, command, scope)
	if err != nil {
		return wire.MessageList{}, err
	}
	rows, err := r.Store.History(ctx, s.TeamID, c.ID, store.HistoryFilter{
		Since: q.Since, Until: q.Until, Contains: q.Contains, Before: cur.After, Limit: q.Limit + 1, Replies: q.Replies,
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
			Command: command, Scope: scope, After: rows[len(rows)-1].TS,
			Dir: wire.CursorOlder,
		}.Encode()
	}
	f, err := r.ConversationFreshness(ctx, s, c)
	if err != nil {
		return wire.MessageList{}, err
	}
	blocks := []wire.Freshness{f}
	if q.Replies {
		pending, err := r.pendingThreads(ctx, s, c.ID, rows)
		if err != nil {
			return wire.MessageList{}, err
		}
		for _, thread := range pending {
			blocks = append(blocks, wire.Freshness{
				Scope: wire.ScopeThread, Conversation: c.ID, ThreadTS: thread, State: wire.FreshHydrating, RepliesPending: true,
			})
		}
	}
	out.Freshness, err = r.Present(ctx, s, blocks...)
	return out, err
}

// pendingThreads returns, in page order, each distinct thread of the replies
// in rows whose stored parent says Slack has replies not fetched yet.
func (r *Reader) pendingThreads(ctx context.Context, s Scope, conversation string, rows []store.Message) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	for _, m := range rows {
		if m.ThreadTS == "" || m.ThreadTS == m.TS || seen[m.ThreadTS] {
			continue
		}
		seen[m.ThreadTS] = true
		parent, err := r.Store.Message(ctx, s.TeamID, conversation, m.ThreadTS)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		pending, err := r.repliesPending(ctx, s, parent)
		if err != nil {
			return nil, err
		}
		if pending {
			out = append(out, m.ThreadTS)
		}
	}
	return out, nil
}

// repliesPending reports whether Slack has replies under parent that the
// archive lacks: latest_reply is past the replies checkpoint and the stored
// replies fall short of reply_count or latest_reply. A live reply can store
// every reply before sync fetches the thread.
func (r *Reader) repliesPending(ctx context.Context, s Scope, parent store.Message) (bool, error) {
	if parent.LatestReply == "" {
		return false, nil
	}
	fetched, _, err := r.Store.Checkpoint(ctx, s.TeamID, parent.Conversation, store.RepliesCheckpoint(parent.TS))
	if err != nil || store.CompareTS(parent.LatestReply, fetched) <= 0 {
		return false, err
	}
	count, newest, err := r.Store.StoredReplies(ctx, s.TeamID, parent.Conversation, parent.TS)
	return count < parent.ReplyCount || store.CompareTS(parent.LatestReply, newest) > 0, err
}

// threadFreshness builds the thread block of parent: c's history block
// scoped to the thread, hydrating too while replies are pending.
func (r *Reader) threadFreshness(ctx context.Context, s Scope, c store.Conversation, parent store.Message) (wire.Freshness, error) {
	f, err := r.ConversationFreshness(ctx, s, c)
	if err != nil {
		return wire.Freshness{}, err
	}
	f.Scope, f.ThreadTS = wire.ScopeThread, parent.TS
	if f.RepliesPending, err = r.repliesPending(ctx, s, parent); f.RepliesPending {
		f.State = wire.FreshHydrating
	}
	return f, err
}

// Message answers `messages get`: one message or reply; a deleted one is
// returned with deleted set and no content.
func (r *Reader) Message(ctx context.Context, s Scope, q wire.MessageQuery) (wire.MessageReply, error) {
	if err := q.Reference.Validate(s.TeamID, s.Workspace); err != nil {
		return wire.MessageReply{}, err
	}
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
	out := wire.MessageReply{Message: recs[0]}
	out.Freshness, err = r.Present(ctx, s, f)
	return out, err
}

// Replies answers `threads replies`: the parent on the first page, then
// replies oldest first. A reply's ts selects its whole thread.
func (r *Reader) Replies(ctx context.Context, s Scope, q wire.RepliesQuery) (wire.MessageList, error) {
	if err := q.Reference.Validate(s.TeamID, s.Workspace); err != nil {
		return wire.MessageList{}, err
	}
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
	f, err := r.threadFreshness(ctx, s, c, parent)
	if err != nil {
		return wire.MessageList{}, err
	}
	if out.LastRead, err = r.lastRead(ctx, s, c.ID, parent.TS); err != nil {
		return wire.MessageList{}, err
	}
	out.Freshness, err = r.Present(ctx, s, f, s.directory(wire.ScopeReadMarkers))
	return out, err
}

func (r *Reader) message(ctx context.Context, s Scope, conversation, ts string) (store.Message, error) {
	m, err := r.Store.Message(ctx, s.TeamID, conversation, ts)
	if errors.Is(err, store.ErrNotFound) {
		return m, failure.New(failure.NotFound, fmt.Sprintf("message %s in %s is not in the archive", ts, conversation),
			fmt.Sprintf("run `slack-cli messages history %s` to see stored messages and their ts", conversation))
	}
	return m, err
}
