package sync

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	authreg "github.com/AndreiD108/slack-cli/internal/auth"
	"github.com/AndreiD108/slack-cli/internal/coverage"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// Repair bounds. Reconciliation after an outage re-reads only what was
// posted while the feed was down; the repair catches what it cannot see.
const (
	// RepairDays is how many weekdays before the outage's day the re-read
	// starts, at local midnight; weekend days between are read, not counted.
	// Edits, reactions, and deletes made during the outage to older messages
	// stay unrecovered.
	RepairDays = 2
	// RepairThreadAge bounds the thread legs: a thread whose root is older
	// gets no recovered replies.
	RepairThreadAge = 60 * 24 * time.Hour
)

// RepairCheckpoint is the checkpoint kind holding a conversation's position
// in the re-read leg of the repair of one outage.
const RepairCheckpoint = "repair"

// repair is the catch-up after an outage, one unit per login, planned once
// the feed is live and member disconnect gaps of the outage are closed. Its
// legs run cheapest first: the subscribed-threads view and Slack search
// raise the latest reply of threads that gained replies, so the reconcile
// units (a higher class) fetch them before the re-read goes on; then each
// member conversation is paged from where its reconciliation began back to
// the RepairDays window, stored, and tombstoned like a reconciliation; one
// with nothing stored in that range is skipped. A conversation's re-read
// position is durable per page; the thread legs start over after a restart. Gaps closed by a later
// outage extend the run: the legs run again and conversations re-read
// before it are re-read once more.
type repair struct {
	c   *crawl
	run *repairRun
}

// repairRun is one repair in progress.
type repairRun struct {
	outage  coverage.Outage
	since   string    // oldest ts the outage may have hidden changes from
	started time.Time // the re-read tombstones only rows written before it
	bottom  string    // oldest ts the re-read reaches
	tops    map[string]string

	threadsBefore string // thread view page start; "" is the newest
	threadsDone   bool
	searchPage    int // search pages read
	searchDone    bool
	raised        int // threads the thread legs marked for a fetch

	queue   []string // conversations left to re-read, most recently active first; nil before listed
	current *repairConv
	reread  int
}

// repairConv is the conversation being re-read.
type repairConv struct {
	id       string
	revision string // membership revision read first; commits require it unchanged
	cursor   repairCursor
}

// repairCursor is a conversation's durable re-read position: the pages go
// from Top back to Bottom, Floor is the oldest ts stored so far. Started is
// the re-read's start in Unix milliseconds: rows written since are not
// compared, so the feed's writes survive the tombstoning.
type repairCursor struct {
	Fence   int64  `json:"fence"`
	Top     string `json:"top"`
	Bottom  string `json:"bottom"`
	Started int64  `json:"started"`
	Floor   string `json:"floor,omitempty"`
	Done    bool   `json:"done,omitempty"`
}

func (r *repair) Key() string  { return "repair" }
func (r *repair) Class() Class { return ClassRepair }

func (r *repair) Step(ctx context.Context) (bool, error) {
	run := r.run
	switch {
	case run == nil:
		return r.begin(ctx)
	case !run.threadsDone:
		return false, r.threadsPage(ctx)
	case !run.searchDone:
		return false, r.searchPage(ctx)
	case run.queue == nil:
		return false, r.list(ctx)
	case run.current == nil && len(run.queue) == 0:
		return r.finish(ctx)
	case run.current == nil:
		return false, r.next(ctx)
	default:
		return false, r.page(ctx)
	}
}

// begin reads the outage owed a repair; none means nothing to do.
func (r *repair) begin(ctx context.Context) (bool, error) {
	outage, ok, err := coverage.UnrepairedOutage(ctx, r.c.store.Reader(), r.c.login.TeamID())
	if err != nil || !ok {
		return true, err
	}
	started := r.c.now()
	// Nothing older than the thread age matters: a thread's replies are
	// newer than its root, and the re-read has its own window.
	since := max(cmp.Or(outage.From, slackTS(outage.OpenedAt)), slackTS(started.Add(-RepairThreadAge)))
	bottom, tops, err := repairRange(ctx, r.c.store.Reader(), r.c.login.TeamID(), outage, r.c.memberFloor(), started.Location())
	if err != nil {
		return false, err
	}
	r.run = &repairRun{outage: outage, since: since, started: started, bottom: bottom, tops: tops}
	r.c.log.Info("downtime repair started", "login", r.c.login.Name(), "since", r.run.since, "window", bottom,
		"outage_opened_at", outage.OpenedAt.UTC().Format(time.RFC3339), "outage_closed_at", outage.ClosedAt.UTC().Format(time.RFC3339))
	return false, nil
}

// threadFloor is the oldest thread root the thread legs consider.
func (run *repairRun) threadFloor() string { return slackTS(run.started.Add(-RepairThreadAge)) }

// list queues every repair target, the most recently active first.
func (r *repair) list(ctx context.Context) error {
	rows, err := coverage.List(ctx, r.c.store.Reader(), r.c.login.TeamID())
	if err != nil {
		return err
	}
	rows = repairTargets(rows, r.run.tops)
	r.c.mu.Lock()
	activity := func(row *coverage.Listed) string {
		return max(r.c.activity[row.ConversationID], row.LatestTS, row.NewestTS)
	}
	slices.SortStableFunc(rows, func(a, b coverage.Listed) int { return cmp.Compare(activity(&b), activity(&a)) })
	r.c.mu.Unlock()
	r.run.queue = make([]string, 0, len(rows))
	for i := range rows {
		r.run.queue = append(r.run.queue, rows[i].ConversationID)
	}
	return nil
}

// repairable keeps the member conversations the repair re-reads: past
// hydration (the window pass reads them whole), not frozen unreadable, and
// not archived (nothing can change in one).
func repairable(rows []coverage.Listed) []coverage.Listed {
	return slices.DeleteFunc(rows, func(r coverage.Listed) bool {
		frozen := r.State == coverage.Partial && (r.Reason == coverage.ReasonLeftPrivate || r.Reason == coverage.ReasonNotMember)
		return !r.Joined || r.Archived || r.State == coverage.Hydrating || frozen
	})
}

// repairTargets keeps the repairable rows with a range in tops.
func repairTargets(rows []coverage.Listed, tops map[string]string) []coverage.Listed {
	return slices.DeleteFunc(repairable(rows), func(r coverage.Listed) bool {
		_, ok := tops[r.ConversationID]
		return !ok
	})
}

// repairRange is what the repair of outage re-reads: from bottom, the
// RepairDays window before outage.Seen (its start when unknown) but not
// below floor, up to each conversation's top in tops, where its
// reconciliation began. A conversation with nothing stored in its range
// has no top: the re-read could only find what its reconciliation read.
func repairRange(ctx context.Context, db coverage.Querier, team string, outage coverage.Outage, floor string, loc *time.Location) (string, map[string]string, error) {
	seen := outage.OpenedAt
	if outage.Seen != "" {
		seen = time.Unix(tsSeconds(outage.Seen), 0)
	}
	bottom := aboveFloor(slackTS(repairWindow(seen.In(loc))), floor)
	tops, err := coverage.UnrepairedFrom(ctx, db, team, outage.Fence, bottom)
	return bottom, tops, err
}

// repairWindow is local midnight RepairDays weekdays before the day of seen.
func repairWindow(seen time.Time) time.Time {
	day := time.Date(seen.Year(), seen.Month(), seen.Day(), 0, 0, 0, 0, seen.Location())
	for n := 0; n < RepairDays; {
		day = day.AddDate(0, 0, -1)
		if wd := day.Weekday(); wd != time.Saturday && wd != time.Sunday {
			n++
		}
	}
	return day
}

// next takes the first queued conversation whose re-read for this outage is
// not done and starts or resumes it; none left ends the queue.
func (r *repair) next(ctx context.Context) error {
	run := r.run
	team := r.c.login.TeamID()
	for len(run.queue) > 0 {
		id := run.queue[0]
		run.queue = run.queue[1:]
		rev, _, err := r.c.store.Checkpoint(ctx, team, id, store.MembershipCheckpoint)
		if err != nil {
			return err
		}
		cur, err := r.loadCursor(ctx, id)
		if err != nil {
			return err
		}
		if cur.Fence == run.outage.Fence && cur.Done {
			continue
		}
		if cur.Fence != run.outage.Fence {
			cur = repairCursor{Fence: run.outage.Fence, Top: run.tops[id], Bottom: run.bottom, Started: r.c.now().UnixMilli()}
		}
		cur.Bottom = aboveFloor(cur.Bottom, r.c.memberFloor())
		run.current = &repairConv{id: id, revision: rev, cursor: cur}
		return nil
	}
	return nil
}

func (r *repair) loadCursor(ctx context.Context, conversation string) (repairCursor, error) {
	raw, ok, err := r.c.store.Checkpoint(ctx, r.c.login.TeamID(), conversation, RepairCheckpoint)
	if err != nil || !ok {
		return repairCursor{}, err
	}
	var cur repairCursor
	if err := json.Unmarshal([]byte(raw), &cur); err != nil {
		return repairCursor{}, fmt.Errorf("repair checkpoint of %s: %w", conversation, err)
	}
	return cur, nil
}

// finish records the outage repaired. Gaps a later outage closed meanwhile
// extend the run: it begins again with the new fence.
func (r *repair) finish(ctx context.Context) (bool, error) {
	run := r.run
	if err := r.c.write(ctx, func(tx *store.TeamTx) error {
		tx.MarkCoverage()
		return coverage.Repaired(ctx, tx.SQL(), tx.Team(), run.outage.Fence, tx.Now())
	}); err != nil {
		return false, err
	}
	r.c.log.Info("downtime repair finished", "login", r.c.login.Name(), "since", run.since,
		"threads_raised", run.raised, "conversations_reread", run.reread, "took", r.c.now().Sub(run.started).Round(time.Second).String())
	r.run = nil
	next, ok, err := coverage.UnrepairedOutage(ctx, r.c.store.Reader(), r.c.login.TeamID())
	if err != nil {
		return false, err
	}
	return !ok || next.Fence <= run.outage.Fence, nil
}

// planRepair gives the login its repair unit while an outage waits for one
// and no member disconnect gap is still open. Unjoined gaps remain unresolved
// until rejoining permits reconciliation; they must not block other repairs.
func (c *crawl) planRepair(ctx context.Context, rows []coverage.Listed, gaps map[string][]coverage.KnownGap) ([]Unit, error) {
	for _, row := range rows {
		if !row.Joined {
			continue
		}
		for _, g := range gaps[row.ConversationID] {
			if g.Reason == coverage.ReasonDisconnect {
				return nil, nil
			}
		}
	}
	_, ok, err := coverage.UnrepairedOutage(ctx, c.store.Reader(), c.login.TeamID())
	if err != nil || !ok {
		return nil, err
	}
	return []Unit{&repair{c: c}}, nil
}

// repairProgress counts the conversations the owed repair has re-read and
// those left; nil when no outage is owed one.
func repairProgress(ctx context.Context, st *store.Store, team string, rows []coverage.Listed, h authreg.History, loc *time.Location) (*wire.SyncProgress, error) {
	outage, ok, err := coverage.UnrepairedOutage(ctx, st.Reader(), team)
	if err != nil || !ok {
		return nil, err
	}
	_, tops, err := repairRange(ctx, st.Reader(), team, outage, floorTS(h.Floor(false)), loc)
	if err != nil {
		return nil, err
	}
	cursors, err := st.Checkpoints(ctx, team, RepairCheckpoint)
	if err != nil {
		return nil, err
	}
	var p wire.SyncProgress
	for _, r := range repairTargets(slices.Clone(rows), tops) {
		var cur repairCursor
		if raw, ok := cursors[r.ConversationID]; ok && json.Unmarshal([]byte(raw), &cur) == nil && cur.Fence == outage.Fence && cur.Done {
			p.Done++
		} else {
			p.Remaining++
		}
	}
	return &p, nil
}
