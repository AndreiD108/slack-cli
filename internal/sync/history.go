package sync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/AndreiD108/slack-cli/internal/apply"

	"github.com/AndreiD108/slack-cli/internal/coverage"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// ThreadLookback is how far back a join's window pass reads at least,
// though older messages are stored: a parent there shows its newest
// replies, and the thread drain fetches them. RescanLookback is the same
// floor for an unjoined channel's rescan, which gets no live events and no
// repair: twice as deep, so a rescan a day late still re-reads what a
// week of outage may have changed.
const (
	ThreadLookback = 7 * 24 * time.Hour
	RescanLookback = 14 * 24 * time.Hour
)

// Pass names in a history checkpoint.
const (
	passWindow = "window"
	passFull   = "full"
	passRescan = "rescan"
)

// cursor is a history pass's durable position. Paging steps back through
// latest = Floor rather than Slack's cursor, so a resume after any downtime
// starts from a timestamp that cannot expire.
type cursor struct {
	Pass   string `json:"pass"`
	Top    string `json:"top,omitempty"`    // window, rescan: newest end, the pass start time
	Bottom string `json:"bottom,omitempty"` // window, rescan: oldest end, exclusive
	Floor  string `json:"floor,omitempty"`  // oldest message stored by this pass; "" before the first page
	Paged  bool   `json:"paged,omitempty"`  // Slack has nothing older in the pass range
	Done   bool   `json:"done,omitempty"`   // rescan: recorded in coverage
	Keep   *kept  `json:"keep,omitempty"`   // coverage proven before a join, merged once the pass reaches it
}

// kept is a covered range a join leaves behind: every message from Oldest to
// Newest is stored.
type kept struct {
	Newest    string `json:"newest"`
	Oldest    string `json:"oldest"`
	Exhausted bool   `json:"exhausted,omitempty"`
	Capped    bool   `json:"capped,omitempty"` // Exhausted by the history floor, which was Oldest
}

// errMoved means the membership revision changed after the step read it:
// the conversation flipped. The step's writes, and a thread in progress,
// are dropped and the next step starts from the new state.
var errMoved = errors.New("membership changed")

// history hydrates one conversation; it is the only unit with its key, so
// member and unjoined passes over one conversation never overlap. A member
// conversation runs the window pass (now back to Window) while hydrating,
// then the full pass back to the oldest message Slack returns. An unjoined
// public channel runs the passes in unjoined.go. Before every page it first
// fetches replies of threads whose parent shows newer replies than stored.
type history struct {
	c            *crawl
	conversation string
	created      int64
	class        Class
	thread       *threadFetch
	joined       bool   // membership the current step read
	revision     string // membership revision read before everything else; commits require it unchanged
	floor        string // the conversation's history floor as the current step read it
}

func (h *history) Key() string  { return "history/" + h.conversation }
func (h *history) Class() Class { return h.class }

func (h *history) Step(ctx context.Context) (bool, error) {
	done, err := h.step(ctx)
	if errors.Is(err, errMoved) {
		h.thread = nil
		return false, nil
	}
	return done, err
}

// step reads the membership revision first: a flip after it fails every
// commit, and a flip before it is visible in every later read.
func (h *history) step(ctx context.Context) (bool, error) {
	if h.thread != nil {
		return false, h.threadPage(ctx)
	}
	team := h.c.login.TeamID()
	rev, _, err := h.c.store.Checkpoint(ctx, team, h.conversation, store.MembershipCheckpoint)
	if err != nil {
		return false, err
	}
	h.revision = rev
	cur, err := h.loadCursor(ctx)
	if err != nil {
		return false, err
	}
	conv, err := h.c.store.Conversation(ctx, team, h.conversation)
	if err != nil {
		return false, err
	}
	row, ok, err := coverage.Get(ctx, h.c.store.Reader(), team, h.conversation)
	if err != nil {
		return false, err
	}
	if !ok || !readable(conv, row) {
		return true, nil
	}
	h.joined = conv.Joined
	if !conv.Joined && h.c.login.History().UnjoinedOff() {
		return true, nil
	}
	h.floor = h.c.historyFloor(conv.Kind, conv.Joined)
	if coverage.CapRaised(&row, h.floor) {
		return false, h.commit(ctx, nil, func(tx *store.TeamTx) error {
			tx.MarkCoverage()
			return coverage.Reopen(ctx, tx.SQL(), team, h.conversation, tx.Now())
		})
	}
	targets, err := h.c.store.ThreadTargets(ctx, team, h.conversation, h.floor, 1)
	if err != nil {
		return false, err
	}
	if len(targets) > 0 {
		h.thread = &threadFetch{target: targets[0]}
		return false, h.threadPage(ctx)
	}
	if conv.Joined {
		return h.memberStep(ctx, row, cur)
	}
	return h.unjoinedStep(ctx, conv, row, cur)
}

// readable reports whether Slack can serve the conversation's history: a
// member conversation, or an unjoined public channel not found unreadable.
func readable(conv store.Conversation, row coverage.Row) bool {
	if row.State == coverage.Partial && (row.Reason == coverage.ReasonLeftPrivate || row.Reason == coverage.ReasonNotMember) {
		return false
	}
	return conv.Joined || conv.Kind == store.KindChannel
}

func (h *history) memberStep(ctx context.Context, row coverage.Row, cur cursor) (bool, error) {
	team := h.c.login.TeamID()
	if row.State == coverage.Partial || (row.State != coverage.Hydrating && row.HistoryExhausted) {
		return true, nil
	}
	if row.State == coverage.Hydrating {
		if cur.Pass != passWindow || row.NewestTS != cur.Top {
			cur = h.newWindow(row)
			if err := h.commit(ctx, &cur, func(tx *store.TeamTx) error {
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
	return h.fullStep(ctx, row, cur)
}

// newWindow starts a window pass at now. Coverage a join left behind is
// kept: the window stops at its newest end (or ThreadLookback, if older)
// and the range merges back once a pass reaches it, so older stored history
// is not fetched again.
func (h *history) newWindow(row coverage.Row) cursor {
	now := h.c.now()
	cur := cursor{Pass: passWindow, Top: slackTS(now), Bottom: slackTS(now.Add(-Window))}
	if row.NewestTS != "" && row.OldestTS != "" {
		cur.Keep = &kept{Newest: row.NewestTS, Oldest: row.OldestTS, Exhausted: row.HistoryExhausted, Capped: row.HistoryCapped}
		cur.Bottom = max(cur.Bottom, min(row.NewestTS, slackTS(now.Add(-ThreadLookback))))
	}
	return cur
}

// fullStep pages the full pass back from cur.Floor. Reaching kept coverage
// jumps to its oldest end (capped there again when the cap stopped it);
// nothing older left records the history exhausted.
func (h *history) fullStep(ctx context.Context, row coverage.Row, cur cursor) (bool, error) {
	team := h.c.login.TeamID()
	if k := cur.Keep; k != nil && cur.Floor != "" && cur.Floor <= k.Newest {
		next := cursor{Pass: passFull, Floor: k.Oldest, Paged: k.Exhausted && !k.Capped}
		return false, h.commit(ctx, &next, func(tx *store.TeamTx) error {
			if k.Capped {
				tx.MarkCoverage()
				return coverage.Cap(ctx, tx.SQL(), team, h.conversation, k.Oldest, tx.Now())
			}
			return coverage.Reach(ctx, tx.SQL(), team, h.conversation, k.Oldest, tx.Now())
		})
	}
	if cur.Paged {
		reason := h.c.planLimitReason(h.created, row.OldestTS)
		return true, h.commit(ctx, nil, func(tx *store.TeamTx) error {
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
// the moved floor, and the coverage it proves in one transaction. A full
// pass stops at the conversation's history floor: messages older than it are
// dropped and the history is exhausted as capped, so the floor is compared
// with message timestamps, never with the clock.
func (h *history) page(ctx context.Context, cur cursor, p slackapi.HistoryParams) error {
	p.Channel = h.conversation
	page, err := h.c.login.Client().History(ctx, p)
	if err != nil {
		return err
	}
	messages, capped := page.Messages, false
	if cap := h.floor; cur.Pass == passFull && cap != "" {
		messages, capped = atOrAfter(messages, cap)
		if capped {
			return h.capPage(ctx, cur, messages, cap)
		}
	}
	if cur.Pass == passRescan && h.floor != "" {
		// A rescan begun under an older floor resumes under the current one.
		messages, _ = atOrAfter(messages, h.floor)
	}
	floor := cur.Floor
	for i := range messages {
		if ts := messages[i].TS; floor == "" || ts < floor {
			floor = ts
		}
	}
	next := cur
	next.Paged = !page.HasMore || floor == cur.Floor
	next.Floor = floor
	if err := h.commit(ctx, &next, func(tx *store.TeamTx) error {
		for i := range messages {
			if err := writeMsg(tx, h.conversation, &messages[i]); err != nil {
				return err
			}
		}
		if floor == "" {
			return nil
		}
		return coverage.Reach(ctx, tx.SQL(), tx.Team(), h.conversation, floor, tx.Now())
	}); err != nil {
		return err
	}
	h.c.wrote(len(messages))
	return h.c.noteAuthors(ctx, authors(messages))
}

// capPage commits the messages of a page that crossed the history floor and
// caps the conversation there; the cursor stays at the floor so a raised
// floor resumes from it.
func (h *history) capPage(ctx context.Context, cur cursor, messages []slackapi.Message, floor string) error {
	next := cursor{Pass: passFull, Floor: floor, Keep: cur.Keep}
	if err := h.commit(ctx, &next, func(tx *store.TeamTx) error {
		for i := range messages {
			if err := writeMsg(tx, h.conversation, &messages[i]); err != nil {
				return err
			}
		}
		tx.MarkCoverage()
		return coverage.Cap(ctx, tx.SQL(), tx.Team(), h.conversation, floor, tx.Now())
	}); err != nil {
		return err
	}
	h.c.wrote(len(messages))
	return h.c.noteAuthors(ctx, authors(messages))
}

// atOrAfter keeps the messages at or after floor and reports whether any
// was older.
func atOrAfter(messages []slackapi.Message, floor string) ([]slackapi.Message, bool) {
	kept := messages[:0:0]
	for i := range messages {
		if messages[i].TS >= floor {
			kept = append(kept, messages[i])
		}
	}
	return kept, len(kept) < len(messages)
}

// finishWindow ends the window pass once its threads are fetched: coverage
// reaches Bottom, the conversation turns stale, and the full pass starts at
// Bottom, unless the conversation is younger than the window.
func (h *history) finishWindow(ctx context.Context, cur cursor) error {
	team := h.c.login.TeamID()
	next := cursor{Pass: passFull, Floor: cur.Bottom, Keep: cur.Keep}
	return h.commit(ctx, &next, func(tx *store.TeamTx) error {
		tx.MarkCoverage()
		if err := coverage.FinishWindow(ctx, tx.SQL(), team, h.conversation, cur.Bottom, tx.Now()); err != nil {
			return err
		}
		if cur.Keep == nil && h.created > 0 && h.created >= tsSeconds(cur.Bottom) {
			return coverage.Exhaust(ctx, tx.SQL(), team, h.conversation, "", tx.Now())
		}
		return nil
	})
}

// commit writes fn, and next as the new checkpoint when non-nil, only while
// the membership revision is still the one this step read.
func (h *history) commit(ctx context.Context, next *cursor, fn func(*store.TeamTx) error) error {
	var raw string
	if next != nil {
		b, err := json.Marshal(next)
		if err != nil {
			return err
		}
		raw = string(b)
	}
	return h.c.write(ctx, func(tx *store.TeamTx) error {
		rev, _, err := tx.Checkpoint(h.conversation, store.MembershipCheckpoint)
		if err != nil {
			return err
		}
		if rev != h.revision {
			return errMoved
		}
		if err := fn(tx); err != nil {
			return err
		}
		if next == nil {
			return nil
		}
		return tx.SetCheckpoint(h.conversation, store.HistoryCheckpoint, raw)
	})
}

func (h *history) loadCursor(ctx context.Context) (cursor, error) {
	raw, ok, err := h.c.store.Checkpoint(ctx, h.c.login.TeamID(), h.conversation, store.HistoryCheckpoint)
	if err != nil {
		return cursor{}, err
	}
	if !ok {
		return cursor{}, nil
	}
	var cur cursor
	if err := json.Unmarshal([]byte(raw), &cur); err != nil {
		return cursor{}, fmt.Errorf("history checkpoint of %s: %w", h.conversation, err)
	}
	return cur, nil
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

// writeMsg stores one history or replies message.
func writeMsg(tx *store.TeamTx, conversation string, m *slackapi.Message) error {
	_, err := apply.WriteMessage(tx, conversation, m)
	return err
}
