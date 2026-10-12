package personal

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/AndreiD108/slack-cli/internal/store/userstate"

	"github.com/AndreiD108/slack-cli/internal/slackapi"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// Writer commits fn in one team transaction.
type Writer func(ctx context.Context, fn func(*store.TeamTx) error) error

// Refresher re-reads one resource from Slack, one call per Step, and
// replaces the stored copy at the last step. When an event changed the
// resource after the refresh began, the commit is refused and the refresh
// starts over.
type Refresher interface {
	Step(ctx context.Context, c *slackapi.Client, write Writer) (done bool, err error)
}

// commit runs a refresh's final write; a refused one reports not done, so
// the next Step starts over.
func commit(ctx context.Context, write Writer, fn func(*store.TeamTx) error) (bool, error) {
	if err := write(ctx, fn); errors.Is(err, userstate.ErrRefreshRaced) {
		return false, nil
	} else if err != nil {
		return true, err
	}
	return true, nil
}

// NewRefresher returns the refresher of resource; nil for an unknown one.
func NewRefresher(resource, user string) Refresher {
	switch resource {
	case Drafts:
		return &draftsRefresh{user: user}
	case Saved:
		return &savedRefresh{}
	case Markers:
		return &markersRefresh{}
	case Sections:
		return sectionsRefresh{}
	}
	return nil
}

// savedRefresh walks every saved.list filter to its last page.
type savedRefresh struct {
	started time.Time
	filter  int
	cursor  string
	items   map[userstate.SavedKey]userstate.SavedItem
}

func (r *savedRefresh) Step(ctx context.Context, c *slackapi.Client, write Writer) (bool, error) {
	if r.items == nil {
		r.items, r.started = map[userstate.SavedKey]userstate.SavedItem{}, time.Now()
	}
	page, err := c.SavedList(ctx, slackapi.SavedFilters[r.filter], r.cursor)
	if err != nil {
		return false, err
	}
	for i := range page.Items {
		it := SavedItem(&page.Items[i])
		if old, ok := r.items[it.Key()]; !ok || it.DateUpdated >= old.DateUpdated {
			r.items[it.Key()] = it
		}
	}
	next := page.ResponseMetadata.NextCursor
	if next != "" && next == r.cursor {
		*r = savedRefresh{}
		return false, fmt.Errorf("saved.list returned cursor %q twice; refresh restarts", next)
	}
	if r.cursor = next; next != "" {
		return false, nil
	}
	if r.filter++; r.filter < len(slackapi.SavedFilters) {
		return false, nil
	}
	items := make([]userstate.SavedItem, 0, len(r.items))
	for _, it := range r.items {
		items = append(items, it)
	}
	started := r.started
	*r = savedRefresh{}
	return commit(ctx, write, func(tx *store.TeamTx) error { return userstate.ReplaceSaved(tx, items, started) })
}

// markersRefresh reads conversation markers from client.counts, then thread
// markers from the first page of subscribed threads, and replaces every
// stored marker with them: a thread off that page has no confirmed marker,
// so it keeps none until a live event sets one.
type markersRefresh struct {
	started time.Time
	markers []userstate.ReadMarker
}

func (r *markersRefresh) Step(ctx context.Context, c *slackapi.Client, write Writer) (bool, error) {
	if r.markers == nil {
		r.started = time.Now()
		counts, err := c.Counts(ctx)
		if err != nil {
			return false, err
		}
		r.markers = []userstate.ReadMarker{}
		for _, list := range [][]slackapi.ConversationCount{counts.Channels, counts.MPIMs, counts.IMs} {
			for _, cc := range list {
				if cc.ID != "" && cc.LastRead != "" {
					r.markers = append(r.markers, userstate.ReadMarker{Conversation: cc.ID, LastRead: cc.LastRead})
				}
			}
		}
		return false, nil
	}
	threads, err := c.ThreadsView(ctx, "", 0)
	if err != nil {
		return false, err
	}
	markers, started := r.markers, r.started
	*r = markersRefresh{}
	for _, t := range threads.Threads {
		if t.Root.Channel != "" && t.Root.ThreadTS != "" && t.Root.LastRead != "" {
			markers = append(markers, userstate.ReadMarker{Conversation: t.Root.Channel, ThreadTS: t.Root.ThreadTS, LastRead: t.Root.LastRead})
		}
	}
	return commit(ctx, write, func(tx *store.TeamTx) error { return userstate.ReplaceReadMarkers(tx, markers, started) })
}

// sectionsRefresh reads the whole sidebar in one call.
type sectionsRefresh struct{}

func (sectionsRefresh) Step(ctx context.Context, c *slackapi.Client, write Writer) (bool, error) {
	started := time.Now()
	listed, err := c.Sections(ctx)
	if err != nil {
		return false, err
	}
	sections := make([]userstate.Section, len(listed))
	for i := range listed {
		sections[i] = Section(&listed[i])
	}
	return commit(ctx, write, func(tx *store.TeamTx) error { return userstate.ReplaceSections(tx, sections, started) })
}
