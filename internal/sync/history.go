package sync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/AndreiD108/slack-cli/internal/coverage"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// HistoryCheckpoint is the checkpoint kind of a conversation's history pass.
const HistoryCheckpoint = "history"

// Pass names in a history checkpoint.
const (
	passWindow = "window"
	passFull   = "full"
)

// cursor is a history pass's durable position. Paging steps back through
// latest = Floor rather than Slack's cursor, so a resume after any downtime
// starts from a timestamp that cannot expire.
type cursor struct {
	Pass   string `json:"pass"`
	Top    string `json:"top,omitempty"`    // window: newest end, the pass start time
	Bottom string `json:"bottom,omitempty"` // window: oldest end, Top minus Window
	Floor  string `json:"floor,omitempty"`  // oldest message stored by this pass; "" before the first page
	Paged  bool   `json:"paged,omitempty"`  // Slack has nothing older in the pass range
}

// history hydrates one member conversation. While coverage is hydrating it
// runs the window pass (now back to Window); afterwards the full pass, back
// to the oldest message Slack returns. Between pages it first fetches
// replies of every thread whose parent shows newer replies than stored.
type history struct {
	c            *crawl
	conversation string
	created      int64
	class        Class
	thread       *threadFetch
}

func (h *history) Key() string  { return "history/" + h.conversation }
func (h *history) Class() Class { return h.class }

func (h *history) Step(ctx context.Context) (bool, error) {
	if h.thread != nil {
		return false, h.threadPage(ctx)
	}
	targets, err := h.c.store.ThreadTargets(ctx, h.c.login.TeamID(), h.conversation, 1)
	if err != nil {
		return false, err
	}
	if len(targets) > 0 {
		h.thread = &threadFetch{target: targets[0]}
		return false, h.threadPage(ctx)
	}
	return h.historyStep(ctx)
}

func (h *history) historyStep(ctx context.Context) (bool, error) {
	team := h.c.login.TeamID()
	row, ok, err := coverage.Get(ctx, h.c.store.Reader(), team, h.conversation)
	if err != nil {
		return false, err
	}
	if !ok || row.State == coverage.Partial || (row.State != coverage.Hydrating && row.HistoryExhausted) {
		return true, nil
	}
	cur, err := h.loadCursor(ctx)
	if err != nil {
		return false, err
	}
	if row.State == coverage.Hydrating {
		if cur.Pass != passWindow || row.NewestTS != cur.Top {
			now := h.c.now()
			cur = cursor{Pass: passWindow, Top: slackTS(now), Bottom: slackTS(now.Add(-Window))}
			if err := h.c.write(ctx, func(tx *store.TeamTx) error {
				if err := h.saveCursor(tx, cur); err != nil {
					return err
				}
				return coverage.BeginPass(ctx, tx.SQL(), team, h.conversation, cur.Top, tx.Now())
			}); err != nil {
				return false, err
			}
		}
		if cur.Paged {
			return true, h.finishWindow(ctx, cur)
		}
		return false, h.page(ctx, cur, slackapi.HistoryParams{Latest: cur.Floor, Oldest: cur.Bottom})
	}
	if cur.Pass != passFull {
		cur = cursor{Pass: passFull, Floor: row.OldestTS}
	}
	if cur.Paged {
		reason := h.c.planLimitReason(h.created, row.OldestTS)
		return true, h.c.write(ctx, func(tx *store.TeamTx) error {
			tx.MarkCoverage()
			return coverage.Exhaust(ctx, tx.SQL(), team, h.conversation, reason, tx.Now())
		})
	}
	// Inclusive: the window's Bottom is a boundary, not a message, and a
	// message exactly on it belongs to neither exclusive range. A repeated
	// Floor message is an identical upsert.
	return false, h.page(ctx, cur, slackapi.HistoryParams{Latest: cur.Floor, Inclusive: cur.Floor != ""})
}

// page fetches one history page below cur.Floor and commits its messages,
// the moved floor, and the coverage it proves in one transaction.
func (h *history) page(ctx context.Context, cur cursor, p slackapi.HistoryParams) error {
	p.Channel = h.conversation
	page, err := h.c.login.Client().History(ctx, p)
	if err != nil {
		return err
	}
	floor := cur.Floor
	for i := range page.Messages {
		if ts := page.Messages[i].TS; floor == "" || ts < floor {
			floor = ts
		}
	}
	next := cur
	next.Paged = !page.HasMore || floor == cur.Floor
	next.Floor = floor
	if err := h.c.write(ctx, func(tx *store.TeamTx) error {
		for i := range page.Messages {
			if err := writeMessage(tx, h.conversation, &page.Messages[i]); err != nil {
				return err
			}
		}
		if err := h.saveCursor(tx, next); err != nil {
			return err
		}
		if floor == "" {
			return nil
		}
		return coverage.Reach(ctx, tx.SQL(), tx.Team(), h.conversation, floor, tx.Now())
	}); err != nil {
		return err
	}
	return h.c.noteAuthors(ctx, authors(page.Messages))
}

// finishWindow ends the window pass once its threads are fetched: coverage
// reaches Bottom, the conversation turns stale, and the full pass starts at
// Bottom, unless the conversation is younger than the window.
func (h *history) finishWindow(ctx context.Context, cur cursor) error {
	team := h.c.login.TeamID()
	return h.c.write(ctx, func(tx *store.TeamTx) error {
		tx.MarkCoverage()
		if err := coverage.FinishWindow(ctx, tx.SQL(), team, h.conversation, cur.Bottom, tx.Now()); err != nil {
			return err
		}
		if err := h.saveCursor(tx, cursor{Pass: passFull, Floor: cur.Bottom}); err != nil {
			return err
		}
		if h.created > 0 && h.created >= tsSeconds(cur.Bottom) {
			return coverage.Exhaust(ctx, tx.SQL(), team, h.conversation, "", tx.Now())
		}
		return nil
	})
}

func (h *history) loadCursor(ctx context.Context) (cursor, error) {
	raw, ok, err := h.c.store.Checkpoint(ctx, h.c.login.TeamID(), h.conversation, HistoryCheckpoint)
	if err != nil || !ok {
		return cursor{}, err
	}
	var cur cursor
	if err := json.Unmarshal([]byte(raw), &cur); err != nil {
		return cursor{}, fmt.Errorf("history checkpoint of %s: %w", h.conversation, err)
	}
	return cur, nil
}

func (h *history) saveCursor(tx *store.TeamTx, cur cursor) error {
	b, err := json.Marshal(cur)
	if err != nil {
		return err
	}
	return tx.SetCheckpoint(h.conversation, HistoryCheckpoint, string(b))
}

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
	if serr, ok := errors.AsType[*slackapi.SlackError](err); ok && serr.Code == "thread_not_found" {
		h.thread = nil
		return h.c.write(ctx, func(tx *store.TeamTx) error {
			return tx.SetCheckpoint(h.conversation, store.RepliesCheckpoint(t.target.TS), t.target.LatestReply)
		})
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
	if err := h.c.write(ctx, func(tx *store.TeamTx) error {
		for i := range page.Messages {
			if err := writeMessage(tx, h.conversation, &page.Messages[i]); err != nil {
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
	if last {
		h.thread = nil
	} else {
		t.cursor = page.Metadata.NextCursor
	}
	return h.c.noteAuthors(ctx, authors(page.Messages))
}

func authors(messages []slackapi.Message) []string {
	seen := map[string]bool{}
	var out []string
	for i := range messages {
		if u := messages[i].User; u != "" && !seen[u] {
			seen[u] = true
			out = append(out, u)
		}
	}
	return out
}
