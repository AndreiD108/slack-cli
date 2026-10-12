package sync

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"time"

	"github.com/AndreiD108/slack-cli/internal/coverage"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// codeNotInChannel is Slack's refusal of a conversation to a non-member.
const codeNotInChannel = "not_in_channel"

// unjoinedStep reads an unjoined public channel, which gets no live events:
// first everything back to the oldest message Slack returns, newest first;
// then, every rescan period, the messages newer than coverage's newest end
// or RescanLookback, whichever is older.
// Coverage stays stale between rescans; last_rescan_at says when the newest
// end was read.
func (h *history) unjoinedStep(ctx context.Context, conv store.Conversation, row coverage.Row, cur cursor) (bool, error) {
	team := h.c.login.TeamID()
	now := h.c.now()
	switch {
	case row.NewestTS == "":
		cur = cursor{Pass: passFull, Top: slackTS(now)}
		if err := h.commit(ctx, &cur, func(tx *store.TeamTx) error {
			tx.MarkCoverage()
			if err := coverage.BeginPass(ctx, tx.SQL(), team, h.conversation, cur.Top, tx.Now()); err != nil {
				return err
			}
			return coverage.Rescanned(ctx, tx.SQL(), team, h.conversation, cur.Top, now, tx.Now())
		}); err != nil {
			return false, err
		}
		return false, h.unjoinedPage(ctx, cur, slackapi.HistoryParams{})
	case !row.HistoryExhausted:
		if cur.Pass != passFull {
			cur = cursor{Pass: passFull, Floor: row.OldestTS}
		}
		if cur.Paged {
			return h.fullStep(ctx, row, cur)
		}
		return false, h.unjoinedPage(ctx, cur, slackapi.HistoryParams{Latest: cur.Floor, Inclusive: cur.Floor != ""})
	}
	rescanning := cur.Pass == passRescan && !cur.Done
	if _, due := h.c.rescanDue(row.LastRescanAt, conv.Archived); !due && !rescanning {
		return true, nil
	}
	if !rescanning {
		cur = cursor{Pass: passRescan, Top: slackTS(now), Bottom: max(min(row.NewestTS, slackTS(now.Add(-RescanLookback))), h.floor)}
	}
	if !cur.Paged {
		return false, h.unjoinedPage(ctx, cur, slackapi.HistoryParams{Latest: cur.Floor, Oldest: cur.Bottom})
	}
	at := time.Unix(tsSeconds(cur.Top), 0)
	cur.Done = true
	return true, h.commit(ctx, &cur, func(tx *store.TeamTx) error {
		tx.MarkCoverage()
		return coverage.Rescanned(ctx, tx.SQL(), team, h.conversation, cur.Top, at, tx.Now())
	})
}

// unjoinedPage is page for an unjoined channel: Slack refusing it to a
// non-member freezes the channel as partial/not_member.
func (h *history) unjoinedPage(ctx context.Context, cur cursor, p slackapi.HistoryParams) error {
	err := h.page(ctx, cur, p)
	if serr, ok := errors.AsType[*slackapi.SlackError](err); ok && serr.Code == codeNotInChannel {
		return h.freezeNotMember(ctx)
	}
	return err
}

func (h *history) freezeNotMember(ctx context.Context) error {
	return h.commit(ctx, nil, func(tx *store.TeamTx) error {
		tx.MarkCoverage()
		return coverage.Freeze(ctx, tx.SQL(), tx.Team(), h.conversation, coverage.ReasonNotMember, tx.Now())
	})
}

// rescanDue returns when an unjoined channel last read at last is due again,
// and whether that time has come. An archived channel that was read once is
// never due.
func (c *crawl) rescanDue(last time.Time, archived bool) (time.Time, bool) {
	if last.IsZero() {
		return time.Time{}, true
	}
	if archived {
		return time.Time{}, false
	}
	at := last.Add(c.login.UnjoinedRescan())
	return at, !c.now().Before(at)
}

// planUnjoined gives every readable unjoined public channel with work left a
// history unit in the unjoined class, the most recently active first, and
// returns when the earliest idle channel's rescan comes due (zero if none).
// Unjoined history days of 0 plan nothing.
func (c *crawl) planUnjoined(rows []coverage.Listed) ([]Unit, time.Time) {
	type planned struct {
		unit     *history
		activity string
	}
	if c.login.History().UnjoinedOff() {
		return nil, time.Time{}
	}
	var out []planned
	var wake time.Time
	floor := c.historyFloor(store.KindChannel, false)
	for i := range rows {
		r := &rows[i]
		if r.Joined || r.Kind != string(store.KindChannel) {
			continue
		}
		if r.State == coverage.Partial && r.Reason != coverage.ReasonPlanLimit {
			continue
		}
		if r.NewestTS != "" && historyDone(&r.Row, floor) {
			at, due := c.rescanDue(r.LastRescanAt, r.Archived)
			if !due {
				if !at.IsZero() && (wake.IsZero() || at.Before(wake)) {
					wake = at
				}
				continue
			}
		}
		out = append(out, planned{
			unit:     &history{c: c, conversation: r.ConversationID, created: r.Created, class: ClassUnjoined},
			activity: max(r.LatestTS, r.NewestTS),
		})
	}
	slices.SortStableFunc(out, func(a, b planned) int { return cmp.Compare(b.activity, a.activity) })
	units := make([]Unit, len(out))
	for i, p := range out {
		units[i] = p.unit
	}
	return units, wake
}
