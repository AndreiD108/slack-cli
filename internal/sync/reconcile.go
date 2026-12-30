package sync

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/AndreiD108/slack-cli/internal/coverage"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// reconcileThreadLimit caps the old threads with unfetched replies one
// reconciliation fetches; the next one takes the rest.
const reconcileThreadLimit = 200

// reconcile brings one member conversation back to current after a gap or
// a finished window: it pages history from the gap's start to now, stores
// what came back, tombstones timeline messages the complete pagination no
// longer returns, and then fetches every thread whose parent changed or
// shows unfetched replies, comparing replies the same way. Its progress
// lives in memory; a restart begins again from the open gaps, and a parent
// whose thread changed keeps a reset replies checkpoint until its thread is
// compared, so the restart finds it as a thread target.
type reconcile struct {
	c            *crawl
	conversation string
	run          *reconcileRun
}

// reconcileRun is one reconciliation in progress.
type reconcileRun struct {
	revision string    // membership revision read first; commits require it unchanged
	from     string    // oldest ts paged, inclusive
	top      string    // newest ts the run proves: its start time
	started  time.Time // rows written after it are not compared
	fence    int64     // newest gap id when the run began; later gaps stay open
	floor    string    // oldest ts returned so far
	paged    bool      // history pagination complete
	cleaned  bool      // timeline absences recorded
	returned map[string]bool
	threads  []*threadCheck // threads still to compare, in order
}

// threadCheck pages one thread's replies from oldest ("" for all).
type threadCheck struct {
	parent   string
	oldest   string
	cursor   string
	floor    string // oldest reply returned
	queued   string // latest reply known when queued; the complete fetch after it proves it
	proven   string // latest reply the fetch proves: queued, Slack's latest_reply on the parent, or the newest reply returned
	returned map[string]bool
}

func (r *reconcile) Key() string  { return "reconcile/" + r.conversation }
func (r *reconcile) Class() Class { return ClassReconcile }

func (r *reconcile) Step(ctx context.Context) (bool, error) {
	done, err := r.step(ctx)
	if notFound(err) && r.run != nil {
		if err = r.c.freezeNotFound(ctx, r.conversation, r.run.revision); err == nil {
			r.run = nil
			return true, nil
		}
	}
	if errors.Is(err, errMoved) {
		r.run = nil
		return false, nil
	}
	return done, err
}

func (r *reconcile) step(ctx context.Context) (bool, error) {
	run := r.run
	switch {
	case run == nil:
		return r.begin(ctx)
	case !run.paged:
		return false, r.page(ctx)
	case !run.cleaned:
		return false, r.clean(ctx)
	case len(run.threads) > 0:
		return false, r.threadPage(ctx)
	default:
		return r.finish(ctx)
	}
}

// begin reads where to start: the oldest open gap; else, for a conversation
// stale since hydration, coverage's newest end, since the feed may have come
// up after it; a current conversation only compares its thread targets. The
// gap fence is read before the gaps, so every gap the run closes was seen.
func (r *reconcile) begin(ctx context.Context) (bool, error) {
	team := r.c.login.TeamID()
	started := r.c.now()
	fence, err := coverage.GapFence(ctx, r.c.store.Reader(), team)
	if err != nil {
		return false, err
	}
	rev, _, err := r.c.store.Checkpoint(ctx, team, r.conversation, store.MembershipCheckpoint)
	if err != nil {
		return false, err
	}
	conv, err := r.c.store.Conversation(ctx, team, r.conversation)
	if err != nil {
		return false, err
	}
	row, ok, err := coverage.Get(ctx, r.c.store.Reader(), team, r.conversation)
	if err != nil || !ok || !conv.Joined || row.State == coverage.Hydrating {
		return true, err
	}
	gaps, err := coverage.OpenGaps(ctx, r.c.store.Reader(), team)
	if err != nil {
		return false, err
	}
	from := oldestFrom(gaps[r.conversation])
	if from == "" && row.State != coverage.Current {
		from = cmp.Or(row.NewestTS, row.OldestTS)
	}
	from = aboveFloor(from, r.c.memberFloor())
	r.run = &reconcileRun{
		revision: rev, from: from, top: slackTS(started), started: started, fence: fence,
		returned: map[string]bool{}, paged: from == "",
	}
	return false, nil
}

// oldestFrom is the oldest start among gaps; "" when none names one.
func oldestFrom(gaps []coverage.KnownGap) string {
	from := ""
	for _, g := range gaps {
		if g.From != "" && (from == "" || store.CompareTS(g.From, from) < 0) {
			from = g.From
		}
	}
	return from
}

// aboveFloor raises a recovery's oldest ts to the history floor, so a gap
// or checkpoint older than the floor never stores messages below it.
func aboveFloor(ts, floor string) string {
	if ts != "" && floor != "" && store.CompareTS(ts, floor) < 0 {
		return floor
	}
	return ts
}

// page fetches one history page between from and the floor, stores it, and
// notes the parents whose thread state differs from the stored one.
func (r *reconcile) page(ctx context.Context) error {
	run := r.run
	page, err := r.c.login.Client().History(ctx, slackapi.HistoryParams{
		Channel: r.conversation, Oldest: run.from, Latest: run.floor, Inclusive: true,
	})
	if err != nil {
		return err
	}
	floor := pageFloor(run.floor, page.Messages)
	var changed []*slackapi.Message
	if err := r.commit(ctx, func(tx *store.TeamTx) error {
		var err error
		changed, err = writePage(tx, r.conversation, page.Messages, run.started)
		return err
	}); err != nil {
		return err
	}
	r.c.wrote(len(page.Messages))
	for i := range page.Messages {
		run.returned[page.Messages[i].TS] = true
	}
	for _, m := range changed {
		run.addThread(m.TS, "", m.LatestReply)
	}
	if page.HasMore && floor == run.floor {
		return fmt.Errorf("slack returned history of %s below %s with nothing older; the page is fetched again", r.conversation, floor)
	}
	run.paged = !page.HasMore
	run.floor = floor
	return r.c.noteAuthors(ctx, authors(page.Messages))
}

// pageFloor is the oldest ts among floor and the messages.
func pageFloor(floor string, messages []slackapi.Message) string {
	for i := range messages {
		if ts := messages[i].TS; floor == "" || store.CompareTS(ts, floor) < 0 {
			floor = ts
		}
	}
	return floor
}

// writePage stores a history page read while comparing with the store and
// returns the parents whose thread gained or changed replies: their replies
// checkpoint is reset so the thread is fetched again. A parent Slack shows
// without replies has its stored replies written before started tombstoned.
func writePage(tx *store.TeamTx, conversation string, messages []slackapi.Message, started time.Time) ([]*slackapi.Message, error) {
	var changed []*slackapi.Message
	for i := range messages {
		m := &messages[i]
		moved, err := threadMoved(tx, conversation, m)
		if err != nil {
			return nil, err
		}
		if err := writeMsg(tx, conversation, m); err != nil {
			return nil, err
		}
		if !moved {
			continue
		}
		if m.ReplyCount == 0 {
			// Slack shows no replies left: there is no thread to fetch.
			stored, err := tx.ReplyTS(conversation, m.TS, "", started)
			if err != nil {
				return nil, err
			}
			if err := tombstone(tx, conversation, stored, nil); err != nil {
				return nil, err
			}
			continue
		}
		changed = append(changed, m)
		if err := tx.SetCheckpoint(conversation, store.RepliesCheckpoint(m.TS), ""); err != nil {
			return nil, err
		}
	}
	return changed, nil
}

// threadMoved reports whether m's reply count or latest reply differs from
// the stored row: a new parent, or a thread that gained or lost replies.
func threadMoved(tx *store.TeamTx, conversation string, m *slackapi.Message) (bool, error) {
	if m.ThreadTS != "" && m.ThreadTS != m.TS {
		return false, nil
	}
	stored, err := tx.Message(conversation, m.TS)
	if errors.Is(err, store.ErrNotFound) {
		return m.ReplyCount > 0, nil
	}
	if err != nil {
		return false, err
	}
	return stored.ReplyCount != m.ReplyCount || stored.LatestReply != m.LatestReply, nil
}

func (run *reconcileRun) addThread(parent, oldest, latest string) {
	for _, t := range run.threads {
		if t.parent == parent {
			if oldest == "" {
				t.oldest = ""
			}
			t.queued = max(t.queued, latest)
			return
		}
	}
	run.threads = append(run.threads, &threadCheck{parent: parent, oldest: oldest, queued: latest, returned: map[string]bool{}})
}

// clean tombstones stored timeline messages from the oldest returned ts to
// top that the pagination did not return and that were last written before
// the run started. Older rows stay: retention explains their absence as
// well as deletion does. Threads with unfetched replies join the run.
func (r *reconcile) clean(ctx context.Context) error {
	run := r.run
	if err := r.commit(ctx, func(tx *store.TeamTx) error {
		if run.floor == "" {
			return nil
		}
		stored, err := tx.TimelineTS(r.conversation, run.floor, run.top, run.started)
		if err != nil {
			return err
		}
		return tombstone(tx, r.conversation, stored, run.returned)
	}); err != nil {
		return err
	}
	targets, err := r.c.store.ThreadTargets(ctx, r.c.login.TeamID(), r.conversation, r.c.memberFloor(), reconcileThreadLimit)
	if err != nil {
		return err
	}
	for _, t := range targets {
		run.addThread(t.TS, t.Fetched, t.LatestReply)
	}
	run.cleaned = true
	return nil
}

// tombstone deletes the stored messages in ts that returned lacks.
func tombstone(tx *store.TeamTx, conversation string, ts []string, returned map[string]bool) error {
	for _, t := range ts {
		if returned[t] {
			continue
		}
		m, err := tx.Message(conversation, t)
		if err != nil {
			return err
		}
		if _, err := tx.DeleteMessage(conversation, t, m.ThreadTS); err != nil {
			return err
		}
	}
	return nil
}

// threadPage fetches one replies page of the first thread. The last page
// tombstones stored replies the fetch did not return, from the oldest
// message it did, and records the parent's latest reply as fetched.
func (r *reconcile) threadPage(ctx context.Context) error {
	run := r.run
	t := run.threads[0]
	page, err := r.c.login.Client().Replies(ctx, slackapi.HistoryParams{
		Channel: r.conversation, TS: t.parent, Oldest: t.oldest, Cursor: t.cursor,
	})
	if serr, ok := errors.AsType[*slackapi.SlackError](err); ok && serr.Code == "thread_not_found" {
		// Slack holds no such thread, so no fetch can return more: the latest
		// reply known when the thread was queued is retired instead of retried
		// on every run. One announced since stays a target.
		if err := r.commit(ctx, func(tx *store.TeamTx) error {
			return markFetched(tx, r.conversation, t.parent, t.queued)
		}); err != nil {
			return err
		}
		run.threads = run.threads[1:]
		return nil
	}
	if err != nil {
		return err
	}
	if next := page.Metadata.NextCursor; next != "" && next == t.cursor {
		t.cursor, t.floor, t.proven, t.returned = "", "", "", map[string]bool{}
		return fmt.Errorf("slack returned replies cursor %q of thread %s twice; the thread is fetched again", next, t.parent)
	}
	last := page.Metadata.NextCursor == ""
	floor, proven := t.floor, max(t.proven, t.queued)
	for i := range page.Messages {
		m := &page.Messages[i]
		ts := m.TS
		if ts == t.parent {
			proven = max(proven, m.LatestReply)
		} else {
			proven = max(proven, ts)
		}
		// Every reply is newer than its parent, so a whole-thread fetch that
		// returned the parent proves the complete reply list.
		if ts == t.parent && t.oldest != "" {
			continue
		}
		if floor == "" || store.CompareTS(ts, floor) < 0 {
			floor = ts
		}
	}
	returned := t.returned
	for i := range page.Messages {
		returned[page.Messages[i].TS] = true
	}
	if err := r.commit(ctx, func(tx *store.TeamTx) error {
		for i := range page.Messages {
			if err := writeMsg(tx, r.conversation, &page.Messages[i]); err != nil {
				return err
			}
		}
		if !last {
			return nil
		}
		if floor != "" {
			stored, err := tx.ReplyTS(r.conversation, t.parent, floor, run.started)
			if err != nil {
				return err
			}
			if err := tombstone(tx, r.conversation, stored, returned); err != nil {
				return err
			}
		}
		return markFetched(tx, r.conversation, t.parent, proven)
	}); err != nil {
		return err
	}
	r.c.wrote(len(page.Messages))
	t.floor, t.proven = floor, proven
	if last {
		run.threads = run.threads[1:]
	} else {
		t.cursor = page.Metadata.NextCursor
	}
	return r.c.noteAuthors(ctx, authors(page.Messages))
}

// markFetched records the parent's thread fetched up to proven; "" proves
// nothing. A reply newer than proven keeps the thread a target.
func markFetched(tx *store.TeamTx, conversation, parent, proven string) error {
	if proven == "" {
		return nil
	}
	return tx.SetCheckpoint(conversation, store.RepliesCheckpoint(parent), proven)
}

// finish closes the gaps opened before the run began and turns the
// conversation current when none is left; a gap opened since stays open, and
// the planner starts another run for it.
func (r *reconcile) finish(ctx context.Context) (bool, error) {
	run := r.run
	err := r.commit(ctx, func(tx *store.TeamTx) error {
		if err := coverage.Reconciled(ctx, tx.SQL(), tx.Team(), r.conversation, run.fence, tx.Now()); err != nil {
			return err
		}
		tx.MarkCoverage()
		live, _, err := tx.Checkpoint(r.conversation, store.LiveCheckpoint)
		if err != nil || store.CompareTS(live, run.top) >= 0 {
			return err
		}
		return tx.SetCheckpoint(r.conversation, store.LiveCheckpoint, run.top)
	})
	if err != nil {
		return false, err
	}
	r.run = nil
	return true, nil
}

// commit writes fn only while the membership revision is the one begin read.
func (r *reconcile) commit(ctx context.Context, fn func(*store.TeamTx) error) error {
	return r.c.write(ctx, func(tx *store.TeamTx) error {
		rev, _, err := tx.Checkpoint(r.conversation, store.MembershipCheckpoint)
		if err != nil {
			return err
		}
		if rev != r.run.revision {
			return errMoved
		}
		return fn(tx)
	})
}
