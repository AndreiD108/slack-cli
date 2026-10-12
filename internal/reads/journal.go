package reads

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"

	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// JournalEvents enriches retained references with current content, never historical bodies.
func (r *Reader) JournalEvents(ctx context.Context, s Scope, identity store.JournalIdentity, entries []store.JournalEntry) ([]wire.InboxEvent, []wire.Freshness, error) {
	check := func() error {
		b, err := r.Store.Journal(ctx, s.TeamID, s.UserID)
		if errors.Is(err, store.ErrJournalIdentity) || err == nil && b.Head.JournalIdentity != identity {
			return failure.New(failure.Conflict, "the login's archive changed while reading this inbox", "run `slack-cli inbox read` again with the intended --login")
		}
		return err
	}
	if err := check(); err != nil {
		return nil, nil, err
	}
	out := make([]wire.InboxEvent, 0, len(entries))
	var freshness []wire.Freshness
	seen := map[string]bool{}
	messages := map[string]*wire.Message{}
	scope, _ := json.Marshal(identity)
	for _, e := range entries {
		v := wire.InboxEvent{EventID: (wire.Cursor{Command: "journal event", Scope: string(scope), After: strconv.FormatInt(e.Sequence, 10), Dir: wire.CursorNext}).Encode(), EventType: string(e.Kind), RecordedAt: e.RecordedAt, Conversation: e.Conversation, TS: e.TS, ThreadTS: e.ThreadTS, AuthorID: e.AuthorID, Reaction: e.Reaction, ActorID: e.ActorID}
		key := e.Conversation + "/" + e.TS
		m, cached := messages[key]
		if !cached {
			row, err := r.Store.Message(ctx, s.TeamID, e.Conversation, e.TS)
			if err != nil && !errors.Is(err, store.ErrNotFound) {
				return nil, nil, err
			}
			if err == nil {
				records, err := r.MessageRecords(ctx, s, e.Conversation, []store.Message{row}, false)
				if err != nil {
					return nil, nil, err
				}
				m = &records[0]
			}
			messages[key] = m
		}
		v.Message = m
		out = append(out, v)
		if seen[e.Conversation] {
			continue
		}
		seen[e.Conversation] = true
		c, err := r.Store.Conversation(ctx, s.TeamID, e.Conversation)
		if errors.Is(err, store.ErrNotFound) {
			c = store.Conversation{ID: e.Conversation}
		} else if err != nil {
			return nil, nil, err
		}
		f, err := r.ConversationFreshness(ctx, s, c)
		if err != nil {
			return nil, nil, err
		}
		freshness = append(freshness, f)
	}
	if err := check(); err != nil {
		return nil, nil, err
	}
	freshness, err := r.Present(ctx, s, freshness...)
	return out, freshness, err
}
