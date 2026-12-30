package sync

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/AndreiD108/slack-cli/internal/slackapi"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// Thread leg page sizes. Search stops at searchPagesMax pages even when
// matches since the outage remain: Slack caps paging there.
const (
	threadsViewLimit = 50
	searchPagesMax   = 100
)

// threadsPage reads one page of the subscribed threads, newest reply first,
// and marks those whose reply count or latest reply differs from the stored
// replies for a whole fetch: a reply the feed applied after the reconnect
// may have moved the fetched mark past one posted during the outage. The
// leg ends at the last page or at a thread whose newest reply predates the
// outage: nothing newer was missed there.
func (r *repair) threadsPage(ctx context.Context) error {
	run := r.run
	page, err := r.c.login.Client().ThreadsView(ctx, run.threadsBefore, threadsViewLimit)
	if r.refused("threads view", err) {
		run.threadsDone = true
		return nil
	}
	if err != nil {
		return err
	}
	last := ""
	floor := run.threadFloor()
	var raised int
	err = r.c.write(ctx, func(tx *store.TeamTx) error {
		raised = 0
		for _, t := range page.Threads {
			root := t.Root
			last = root.LatestReply
			if root.Channel == "" || root.ThreadTS == "" || root.LatestReply == "" || store.CompareTS(root.LatestReply, run.since) < 0 ||
				store.CompareTS(root.ThreadTS, floor) < 0 {
				continue
			}
			moved, err := tx.RepairThreadState(root.Channel, root.ThreadTS, root.ReplyCount, root.LatestReply)
			if err != nil {
				return err
			}
			if moved {
				raised++
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	run.raised += raised
	if last != "" && last == run.threadsBefore {
		return fmt.Errorf("slack returned the threads view below %s again; the page is fetched again", last)
	}
	run.threadsDone = !page.HasMore || last == "" || store.CompareTS(last, run.since) < 0
	run.threadsBefore = last
	return nil
}

// searchPage reads one page of Slack search for thread messages posted
// since the day before the outage, newest first, and raises the stored reply
// state of threads in member conversations whose replies it shows. The leg
// ends at the last page or at a match older than the outage; an outage with
// more thread messages than the page cap holds ends it short, logged.
func (r *repair) searchPage(ctx context.Context) error {
	run := r.run
	day := time.Unix(tsSeconds(run.since), 0).UTC().Add(-24 * time.Hour)
	page, err := r.c.login.Client().SearchMessages(ctx, slackapi.SearchParams{
		Query: "after:" + day.Format(time.DateOnly) + " is:thread", Page: run.searchPage + 1, Count: slackapi.SearchLimit,
	})
	if r.refused("search", err) {
		run.searchDone = true
		return nil
	}
	if err != nil {
		return err
	}
	floor := run.threadFloor()
	team := r.c.login.TeamID()
	type reply struct{ conversation, parent, ts string }
	var replies []reply
	older := false
	for _, m := range page.Matches {
		if store.CompareTS(m.TS, run.since) < 0 {
			older = true
			break
		}
		parent := m.ThreadTS()
		if parent == "" || parent == m.TS || store.CompareTS(parent, floor) < 0 {
			continue
		}
		conv, err := r.c.store.Conversation(ctx, team, m.Channel.ID)
		if errors.Is(err, store.ErrNotFound) || (err == nil && !conv.Joined) {
			continue
		}
		if err != nil {
			return err
		}
		replies = append(replies, reply{m.Channel.ID, parent, m.TS})
	}
	var raised int
	if len(replies) > 0 {
		if err := r.c.write(ctx, func(tx *store.TeamTx) error {
			raised = 0
			for _, rp := range replies {
				moved, err := tx.NoteLatestReply(rp.conversation, rp.parent, rp.ts)
				if err != nil {
					return err
				}
				if moved {
					raised++
					if err := refetchThread(tx, rp.conversation, rp.parent); err != nil {
						return err
					}
				}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	run.raised += raised
	run.searchPage++
	run.searchDone = older || len(page.Matches) == 0 || run.searchPage >= min(page.Pages, searchPagesMax)
	if run.searchDone && !older && page.Pages > searchPagesMax {
		r.c.log.Warn("downtime repair search leg stopped at the page cap; older replies of the outage are left to the re-read",
			"login", r.c.login.Name(), "pages", page.Pages, "read", run.searchPage)
	}
	return nil
}

// refetchThread resets the parent's replies checkpoint, so the drain fetches
// the whole thread and compares it, replies deleted in the outage included,
// instead of only the replies after the last fetch.
func refetchThread(tx *store.TeamTx, conversation, parent string) error {
	return tx.SetCheckpoint(conversation, store.RepliesCheckpoint(parent), "")
}

// refused reports whether Slack answered a thread leg's method with an
// error of its own, which no retry changes: the leg is skipped and logged,
// so the repair never holds the lower classes. Transport and rate-limit
// errors are retried by the scheduler as for any unit.
func (r *repair) refused(leg string, err error) bool {
	serr, ok := errors.AsType[*slackapi.SlackError](err)
	if !ok {
		return false
	}
	r.c.log.Warn("downtime repair leg refused by Slack; skipped", "login", r.c.login.Name(), "leg", leg, "code", serr.Code)
	return true
}

// page re-reads one history page of the current conversation, from its
// floor back toward the window's bottom: messages are stored, every parent
// with replies becomes a whole-thread fetch target (a reply edited or
// reacted to during the outage leaves the parent unchanged), and stored
// timeline messages of the page's range that Slack no longer returns are
// tombstoned. The cursor is committed with the page, so a restart resumes
// at the next page. A membership flip drops the conversation.
func (r *repair) page(ctx context.Context) error {
	run := r.run
	cur := run.current
	top := cmp.Or(cur.cursor.Floor, cur.cursor.Top)
	page, err := r.c.login.Client().History(ctx, slackapi.HistoryParams{
		Channel: cur.id, Oldest: cur.cursor.Bottom, Latest: top, Inclusive: true,
	})
	if notFound(err) {
		err = r.c.freezeNotFound(ctx, cur.id, cur.revision)
		if err == nil || errors.Is(err, errMoved) {
			run.current = nil
			return nil
		}
	}
	if err != nil {
		return err
	}
	floor := pageFloor(cur.cursor.Floor, page.Messages)
	if page.HasMore && (floor == "" || floor == cur.cursor.Floor) {
		return fmt.Errorf("slack returned history of %s below %s with nothing older; the page is fetched again", cur.id, floor)
	}
	next := cur.cursor
	next.Done = !page.HasMore || store.CompareTS(floor, cur.cursor.Bottom) <= 0
	// The last page proves the range down to the bottom: nothing stored
	// below the oldest message returned survives either.
	from := floor
	if next.Done {
		from = cur.cursor.Bottom
	}
	next.Floor = cmp.Or(floor, cur.cursor.Bottom)
	raw, err := json.Marshal(next)
	if err != nil {
		return err
	}
	started := time.UnixMilli(cur.cursor.Started)
	returned := make(map[string]bool, len(page.Messages))
	for i := range page.Messages {
		returned[page.Messages[i].TS] = true
	}
	err = r.c.write(ctx, func(tx *store.TeamTx) error {
		rev, _, err := tx.Checkpoint(cur.id, store.MembershipCheckpoint)
		if err != nil {
			return err
		}
		if rev != cur.revision {
			return errMoved
		}
		if _, err := writePage(tx, cur.id, page.Messages, started); err != nil {
			return err
		}
		for i := range page.Messages {
			m := &page.Messages[i]
			if m.ReplyCount == 0 || (m.ThreadTS != "" && m.ThreadTS != m.TS) {
				continue
			}
			if err := refetchThread(tx, cur.id, m.TS); err != nil {
				return err
			}
			tx.MarkCoverage()
		}
		stored, err := tx.TimelineTS(cur.id, from, top, started)
		if err != nil {
			return err
		}
		if err := tombstone(tx, cur.id, stored, returned); err != nil {
			return err
		}
		return tx.SetCheckpoint(cur.id, RepairCheckpoint, string(raw))
	})
	if errors.Is(err, errMoved) {
		run.current = nil
		return nil
	}
	if err != nil {
		return err
	}
	r.c.wrote(len(page.Messages))
	cur.cursor = next
	if next.Done {
		run.current = nil
		run.reread++
	}
	return r.c.noteAuthors(ctx, authors(page.Messages))
}
