package sync

import (
	"cmp"
	"context"
	"log/slog"
	"slices"
	stdsync "sync"
	"time"

	authreg "github.com/AndreiD108/slack-cli/internal/auth"
	"github.com/AndreiD108/slack-cli/internal/coverage"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// Login is the session side of one login: session.Runtime implements it.
type Login interface {
	Name() string
	Workspace() string
	TeamID() string
	UserID() string
	Client() *slackapi.Client
	Scope() store.Scope
	// UnjoinedRescan is how often unjoined public channels are re-read. It
	// is read at every plan, so a change applies at the next re-plan.
	UnjoinedRescan() time.Duration
	// History is the login's history settings, which give every
	// conversation its floor. Read at every plan and page, so a change
	// applies at once.
	History() authreg.History
}

// Window is how far back the window class reaches.
const Window = 30 * 24 * time.Hour

// limitedPlanVisible is how much history a free workspace shows.
const limitedPlanVisible = 90 * 24 * time.Hour

// crawl is one login's hydration: the store, the login, and what bootstrap
// learned that units share.
type crawl struct {
	login Login
	scope store.Scope // the generation this crawl fetches under; a re-login starts a new crawl
	store *store.Store
	log   *slog.Logger
	now   func() time.Time
	sched *Scheduler

	mu            stdsync.Mutex
	verified      bool // auth.test answered the login's team and user
	live          bool // the feed is connected; reconciliation waits for it
	bootstrapped  bool
	plan          *string              // workspace plan; nil until bootstrap reads it
	activity      map[string]string    // conversation → Slack's latest message ts
	missing       map[string]bool      // authors to fetch with users.info
	tried         map[string]bool      // authors users.info could not resolve this run
	listedAt      time.Time            // start of the last complete conversations listing
	usersListedAt time.Time            // start of the last complete users listing
	liveSince     time.Time            // when the feed last went live
	relisted      map[string]bool      // unknown conversations that brought a listing forward
	groupsTried   map[string]bool      // group DMs whose members Slack refused this run
	refreshedAt   map[string]time.Time // organization resource → start of its last complete refresh
	stale         map[string]bool      // organization resources an event could not complete
	dirty         map[string]time.Time // organization resource → last event it could not complete, until a later refresh
	unavailable   map[string]bool      // organization resources Slack refused this run
	wake          *time.Timer          // re-plans when the next refresh or rescan comes due

	rates rates
}

// newCrawl builds a login's crawl; onPhase (nil for none) is the scheduler's
// phase hook.
func newCrawl(login Login, st *store.Store, log *slog.Logger, now func() time.Time, workers int, onPhase func(string)) *crawl {
	c := &crawl{
		login: login, scope: login.Scope(), store: st, log: log, now: now, missing: map[string]bool{}, tried: map[string]bool{},
		relisted: map[string]bool{}, groupsTried: map[string]bool{}, refreshedAt: map[string]time.Time{}, stale: map[string]bool{},
		dirty:       map[string]time.Time{},
		unavailable: map[string]bool{},
	}
	c.sched = NewScheduler(Options{
		Planners: []Planner{c.planAll},
		Workers:  workers,
		Changed:  st.CoverageChanged,
		Log:      log,
		Now:      now,
		OnPhase:  onPhase,
	})
	return c
}

func (c *crawl) write(ctx context.Context, fn func(*store.TeamTx) error) error {
	return c.store.WriteTeam(ctx, c.scope, fn)
}

// wrote counts n messages a unit stored for the message rate.
func (c *crawl) wrote(n int) {
	c.rates.wrote(c.now(), n)
}

// run runs the scheduler until ctx ends.
func (c *crawl) run(ctx context.Context) error {
	defer c.arm(time.Time{})
	return c.sched.Run(ctx)
}

// planAll derives every unit. Unjoined channels are planned only when no
// higher-class work is left, so a rescan never runs beside it; a new
// higher-class unit drops them at the next re-plan.
func (c *crawl) planAll(ctx context.Context) ([]Unit, error) {
	c.mu.Lock()
	units, wake := c.planListing()
	if c.bootstrapped && len(c.missing) > 0 {
		units = append(units, &users{c: c})
	}
	verified := c.verified
	c.mu.Unlock()
	if !verified {
		c.arm(wake)
		return units, nil
	}
	rows, err := coverage.List(ctx, c.store.Reader(), c.login.TeamID())
	if err != nil {
		return nil, err
	}
	t, _ := tiers(rows, c.login.History())
	units = append(units, c.planHistory(rows)...)
	if group, err := c.nextGroup(ctx); err != nil {
		return nil, err
	} else if group != "" {
		units = append(units, &groupMembers{c: c})
	}
	if c.isLive() {
		gaps, err := coverage.OpenGaps(ctx, c.store.Reader(), c.login.TeamID())
		if err != nil {
			return nil, err
		}
		threads, err := c.store.ThreadTargetConversations(ctx, c.login.TeamID(), c.memberFloor())
		if err != nil {
			return nil, err
		}
		units = append(units, c.planReconcile(rows, gaps, threads)...)
		repair, err := c.planRepair(ctx, rows, gaps)
		if err != nil {
			return nil, err
		}
		units = append(units, repair...)
		c.rates.planned(t, len(repair) > 0)
	} else {
		c.rates.planned(t, true)
	}
	if len(units) == 0 {
		var rescan time.Time
		units, rescan = c.planUnjoined(rows)
		wake = earlier(wake, rescan)
	}
	c.mu.Lock()
	own, due := c.planPersonal()
	c.mu.Unlock()
	units = append(units, own...)
	c.arm(earlier(wake, due))
	return units, nil
}

// earlier is the earlier of two times; a zero time is never earlier.
func earlier(a, b time.Time) time.Time {
	if a.IsZero() || (!b.IsZero() && b.Before(a)) {
		return b
	}
	return a
}

// arm schedules a re-plan at at; zero cancels it.
func (c *crawl) arm(at time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.wake != nil {
		c.wake.Stop()
		c.wake = nil
	}
	if !at.IsZero() {
		c.wake = time.AfterFunc(max(at.Sub(c.now()), 0), c.sched.Replan)
	}
}

// planHistory gives every member conversation that is not frozen and not
// exhausted a history unit: window while hydrating, full afterwards. A
// conversation capped at a floor since raised counts as not exhausted.
// Within a class, the most recently active conversation comes first.
func (c *crawl) planHistory(rows []coverage.Listed) []Unit {
	c.mu.Lock()
	type planned struct {
		unit     *history
		activity string
	}
	var out []planned
	floor := c.memberFloor()
	for i := range rows {
		r := &rows[i]
		if !r.Joined || r.State == coverage.Partial {
			continue
		}
		class := ClassWindow
		if r.State != coverage.Hydrating {
			if historyDone(&r.Row, floor) {
				continue
			}
			class = ClassFull
		}
		out = append(out, planned{
			unit:     &history{c: c, conversation: r.ConversationID, created: r.Created, class: class},
			activity: max(c.activity[r.ConversationID], r.LatestTS),
		})
	}
	c.mu.Unlock()
	slices.SortStableFunc(out, func(a, b planned) int {
		return cmp.Or(cmp.Compare(a.unit.class, b.unit.class), cmp.Compare(b.activity, a.activity))
	})
	units := make([]Unit, len(out))
	for i, p := range out {
		units[i] = p.unit
	}
	return units
}

// planReconcile gives every member conversation past its window that is
// stale, has an open gap, or holds a thread with unfetched replies a
// reconcile unit. It runs only while the feed is live: a reconciliation then
// leaves nothing between its end and the feed.
func (c *crawl) planReconcile(rows []coverage.Listed, gaps map[string][]coverage.KnownGap, threads map[string]bool) []Unit {
	var units []Unit
	for i := range rows {
		r := &rows[i]
		if !r.Joined || r.State == coverage.Hydrating {
			continue
		}
		if r.State == coverage.Stale || r.State == coverage.Gap || len(gaps[r.ConversationID]) > 0 || threads[r.ConversationID] {
			units = append(units, &reconcile{c: c, conversation: r.ConversationID})
		}
	}
	return units
}

// setLive records whether the feed is live and re-plans.
func (c *crawl) setLive(live bool) {
	c.mu.Lock()
	changed := c.live != live
	c.live = live
	if changed && live {
		c.liveSince = c.now()
	}
	c.mu.Unlock()
	if changed {
		c.sched.Replan()
	}
}

func (c *crawl) isLive() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.live
}

// noteAuthors queues authors without a users row for users.info.
func (c *crawl) noteAuthors(ctx context.Context, authors []string) error {
	missing, err := c.store.MissingUsers(ctx, c.login.TeamID(), authors, len(authors)+1)
	if err != nil {
		return err
	}
	c.addMissing(missing)
	return nil
}

func (c *crawl) addMissing(ids []string) {
	c.mu.Lock()
	added := false
	for _, id := range ids {
		if !c.tried[id] && !c.missing[id] {
			c.missing[id] = true
			added = true
		}
	}
	c.mu.Unlock()
	if added {
		c.sched.Replan()
	}
}

// historyFloor is a conversation's history floor as a Slack timestamp; ""
// when the login has none.
func (c *crawl) historyFloor(kind store.Kind, joined bool) string {
	return effectiveFloor(c.login.History(), kind, joined)
}

// memberFloor is the history floor every joined conversation shares.
func (c *crawl) memberFloor() string {
	return floorTS(c.login.History().Floor(false))
}

// effectiveFloor is the floor of a conversation of kind as a Slack
// timestamp; "" for none.
func effectiveFloor(h authreg.History, kind store.Kind, joined bool) string {
	return floorTS(h.Floor(store.UnjoinedPublic(kind, joined)))
}

// floorTS is a history floor as a Slack timestamp; "" for none.
func floorTS(floor time.Time) string {
	if floor.IsZero() {
		return ""
	}
	return slackTS(floor)
}

// capRaised reports whether a capped conversation's floor moved older than
// where it stopped, so its history pass has more to fetch.
func capRaised(r *coverage.Row, floor string) bool {
	return r.HistoryCapped && floor != "" && r.OldestTS > floor
}

// historyDone reports whether a conversation's history reaches what floor
// asks for: Slack returned nothing older, or it stopped at floor. The
// planner and the tier counts share it.
func historyDone(r *coverage.Row, floor string) bool {
	return r.HistoryExhausted && !capRaised(r, floor)
}

// planLimitReason is coverage.ReasonPlanLimit when exhausted history may be
// cut by a free plan: the conversation predates the plan's visible window
// and nothing older than that window came back.
func (c *crawl) planLimitReason(created int64, oldest string) string {
	c.mu.Lock()
	plan := c.plan
	c.mu.Unlock()
	if plan == nil || (*plan != "" && *plan != "free") {
		return ""
	}
	cutoff := c.now().Add(-limitedPlanVisible).Unix()
	if created <= 0 || created >= cutoff {
		return ""
	}
	if oldest != "" && tsSeconds(oldest) < cutoff {
		return ""
	}
	return coverage.ReasonPlanLimit
}
