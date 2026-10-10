package sync

import (
	"context"
	"errors"
	"fmt"

	"github.com/AndreiD108/slack-cli/internal/slackapi"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// threadFetch pages one thread's replies; its Slack cursor lives in memory,
// and a restart fetches the thread again from Fetched.
type threadFetch struct {
	target store.ThreadTarget
	cursor string
}

// threadPage fetches one replies page. The last page records the parent's
// latest_reply as fetched, in the same transaction as the replies. A thread
// Slack no longer has is recorded as fetched too, so it is not retried.
func (h *history) threadPage(ctx context.Context) error {
	t := h.thread
	page, err := h.c.login.Client().Replies(ctx, slackapi.HistoryParams{
		Channel: h.conversation, TS: t.target.TS, Oldest: t.target.Fetched, Cursor: t.cursor,
	})
	if serr, ok := errors.AsType[*slackapi.SlackError](err); ok {
		switch {
		case serr.Code == "thread_not_found":
			h.thread = nil
			return h.commit(ctx, nil, func(tx *store.TeamTx) error {
				return tx.SetCheckpoint(h.conversation, store.RepliesCheckpoint(t.target.TS), t.target.LatestReply)
			})
		case serr.Code == codeNotInChannel && !h.joined:
			h.thread = nil
			return h.freezeNotMember(ctx)
		}
	}
	if err != nil {
		h.thread = nil
		return err
	}
	if next := page.Metadata.NextCursor; next != "" && next == t.cursor {
		h.thread = nil
		return fmt.Errorf("slack returned replies cursor %q of thread %s twice; the thread is fetched again", next, t.target.TS)
	}
	last := page.Metadata.NextCursor == ""
	if err := h.commit(ctx, nil, func(tx *store.TeamTx) error {
		for i := range page.Messages {
			if err := writeMsg(tx, h.conversation, &page.Messages[i]); err != nil {
				return err
			}
		}
		if !last {
			return nil
		}
		return tx.SetCheckpoint(h.conversation, store.RepliesCheckpoint(t.target.TS), t.target.LatestReply)
	}); err != nil {
		h.thread = nil
		return err
	}
	h.c.wrote(len(page.Messages))
	if last {
		h.thread = nil
	} else {
		t.cursor = page.Metadata.NextCursor
	}
	return h.c.noteAuthors(ctx, authors(page.Messages))
}
