package sync

import (
	"context"
	"errors"
	"maps"
	"time"

	"github.com/AndreiD108/slack-cli/internal/personal"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// PersonalRefresh is how often the login's organization resources are read
// again after their first refresh in a run.
const PersonalRefresh = time.Hour

// personalUnit re-reads one organization resource whole. The first refresh
// of a run is bootstrap class; later ones run in the refresh class.
type personalUnit struct {
	c        *crawl
	resource string
	class    Class
	r        personal.Refresher
	started  time.Time
}

func (u *personalUnit) Key() string  { return "personal/" + u.resource }
func (u *personalUnit) Class() Class { return u.class }

func (u *personalUnit) Step(ctx context.Context) (bool, error) {
	c := u.c
	if u.started.IsZero() {
		u.started = c.now()
		c.mu.Lock()
		delete(c.stale, u.resource)
		c.mu.Unlock()
	}
	done, err := u.r.Step(ctx, c.login.Client(), func(ctx context.Context, fn func(*store.TeamTx) error) error {
		return c.write(ctx, fn)
	})
	if se, refused := errors.AsType[*slackapi.SlackError](err); refused && (u.resource != personal.Drafts || se.Code == "unknown_method" || se.Code == "not_allowed_token_type") && !errors.Is(err, slackapi.ErrSessionInvalid) {
		c.log.Warn("organization resource unavailable; not refreshed again this run", "resource", u.resource, "error", err)
		c.mu.Lock()
		c.unavailable[u.resource] = true
		c.mu.Unlock()
		return true, nil
	}
	if !done {
		return false, err
	}
	if err == nil {
		c.mu.Lock()
		c.refreshedAt[u.resource] = u.started
		if u.resource == personal.Drafts {
			c.refreshedAt[u.resource] = c.now()
		}
		if mark, ok := c.dirty[u.resource]; ok && mark.Before(u.started) {
			delete(c.dirty, u.resource)
		}
		c.mu.Unlock()
	}
	u.started = time.Time{}
	return err == nil, err
}

// planPersonal returns a unit for every resource never refreshed this run,
// marked stale, refreshed before the feed last went live, or older than
// PersonalRefresh; and when the next one comes due. A resource Slack refused
// is skipped for the rest of the run. Callers hold c.mu.
func (c *crawl) planPersonal() ([]Unit, time.Time) {
	var units []Unit
	var wake time.Time
	for _, res := range personal.Resources {
		if c.unavailable[res] {
			continue
		}
		at, ok := c.refreshedAt[res]
		period := PersonalRefresh
		if res == personal.Drafts {
			period = personal.DraftRefreshInterval
		}
		due := at.Add(period)
		refreshedLive := !c.live || !at.Before(c.liveSince)
		if ok && !c.stale[res] && refreshedLive && c.now().Before(due) {
			if wake.IsZero() || due.Before(wake) {
				wake = due
			}
			continue
		}
		class := ClassRefresh
		if !ok || res == personal.Drafts {
			class = ClassBootstrap
		}
		units = append(units, &personalUnit{c: c, resource: res, class: class, r: personal.NewRefresher(res, c.login.UserID())})
	}
	return units, wake
}

// confirmedRefreshes is refreshedAt without the resources an event could
// not complete since their last refresh began. Callers hold c.mu.
func (c *crawl) confirmedRefreshes() map[string]time.Time {
	out := maps.Clone(c.refreshedAt)
	for res := range c.dirty {
		delete(out, res)
	}
	return out
}

// refreshKind marks the resource an event kind belongs to stale; false for
// a kind no resource refresh repairs.
func (c *crawl) refreshKind(kind string) bool {
	res := personal.ResourceOf(kind)
	if res == "" {
		return false
	}
	c.mu.Lock()
	c.stale[res] = true
	c.dirty[res] = c.now()
	c.mu.Unlock()
	c.sched.Replan()
	return true
}
