package reads

import (
	"context"
	"errors"
	"fmt"

	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// Around answers `messages around`: the message at ts with its nearest
// stored neighbours, oldest first, in its thread when it is a reply and in
// the top level otherwise.
func (r *Reader) Around(ctx context.Context, s Scope, q wire.AroundQuery) (wire.AroundReply, error) {
	if err := q.Reference.Validate(s.TeamID, s.Workspace); err != nil {
		return wire.AroundReply{}, err
	}
	c, err := r.conversation(ctx, s, q.Conversation)
	if err != nil {
		return wire.AroundReply{}, err
	}
	anchor, err := r.Store.Message(ctx, s.TeamID, c.ID, q.TS)
	if errors.Is(err, store.ErrNotFound) || (err == nil && anchor.Deleted) {
		return wire.AroundReply{}, failure.New(failure.NotFound,
			fmt.Sprintf("message %s in %s is not in the archive", q.TS, c.ID),
			fmt.Sprintf("run `slack-cli messages history %s` to see stored messages and their ts; its freshness says whether history is still loading", c.ID))
	}
	if err != nil {
		return wire.AroundReply{}, err
	}
	out := wire.AroundReply{Container: wire.ContainerTopLevel}
	if anchor.ThreadTS != "" && anchor.ThreadTS != anchor.TS {
		out.Container, out.ThreadTS = wire.ContainerThread, anchor.ThreadTS
	}
	older, newer, err := r.Store.Around(ctx, s.TeamID, c.ID, anchor.TS, out.ThreadTS, q.Before, q.After)
	if err != nil {
		return wire.AroundReply{}, err
	}
	out.Before, out.After = len(older), len(newer)
	rows := append(append(older, anchor), newer...)
	if out.Items, err = r.MessageRecords(ctx, s, c.ID, rows, q.Full); err != nil {
		return wire.AroundReply{}, err
	}
	out.Items[len(older)].Anchor = true
	f, err := r.aroundFreshness(ctx, s, c, out.ThreadTS)
	if err != nil {
		return wire.AroundReply{}, err
	}
	out.Freshness, err = r.Present(ctx, s, f)
	return out, err
}

// aroundFreshness is the thread block when the container is a thread, else
// the conversation's history block.
func (r *Reader) aroundFreshness(ctx context.Context, s Scope, c store.Conversation, threadTS string) (wire.Freshness, error) {
	if threadTS == "" {
		return r.ConversationFreshness(ctx, s, c)
	}
	parent, err := r.Store.Message(ctx, s.TeamID, c.ID, threadTS)
	if errors.Is(err, store.ErrNotFound) {
		parent, err = store.Message{Conversation: c.ID, TS: threadTS}, nil
	}
	if err != nil {
		return wire.Freshness{}, err
	}
	return r.threadFreshness(ctx, s, c, parent)
}
