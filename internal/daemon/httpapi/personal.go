package httpapi

import (
	"context"
	"net/http"
	"net/url"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/mutate"
	"github.com/AndreiD108/slack-cli/internal/reads"
)

// personalRoutes registers the organization reads: saved items, reminders,
// and sections.
func (c *Content) personalRoutes(mux *http.ServeMux) {
	mux.Handle("GET "+wire.PathSaved, serve(c, func(ctx context.Context, s reads.Scope, v url.Values) (any, error) {
		q, err := wire.ParseSavedQuery(v)
		if err != nil {
			return nil, err
		}
		return c.Reads.Saved(ctx, s, q)
	}))
	mux.Handle("GET "+wire.PathReminders, serve(c, func(ctx context.Context, s reads.Scope, v url.Values) (any, error) {
		q, err := wire.ParseSavedQuery(v)
		if err != nil {
			return nil, err
		}
		return c.Reads.Reminders(ctx, s, q)
	}))
	mux.Handle("GET "+wire.PathSections, serve(c, func(ctx context.Context, s reads.Scope, _ url.Values) (any, error) {
		return c.Reads.Sections(ctx, s)
	}))
}

// personalRoutes registers the organization writes, each behind consent.
func (m *Mutations) personalRoutes(mux *http.ServeMux) {
	mux.Handle("POST "+wire.PathSavedAdd, mutation(m, m.Mutator.SavedAdd))
	mux.Handle("POST "+wire.PathSavedComplete, mutation(m, m.Mutator.SavedComplete))
	mux.Handle("POST "+wire.PathSavedRemove, mutation(m, m.Mutator.SavedRemove))
	mux.Handle("POST "+wire.PathReminderAdd, mutation(m, m.Mutator.ReminderAdd))
	mux.Handle("POST "+wire.PathReminderComplete, mutation(m, m.Mutator.ReminderComplete))
	mux.Handle("POST "+wire.PathReminderDelete, mutation(m, m.Mutator.ReminderDelete))
	mux.Handle("POST "+wire.PathReadMark, mutation(m, func(ctx context.Context, l mutate.Login, req wire.ReadMarkRequest) (any, error) {
		return m.Mutator.Mark(ctx, l, req, true)
	}))
	mux.Handle("POST "+wire.PathReadUnmark, mutation(m, func(ctx context.Context, l mutate.Login, req wire.ReadMarkRequest) (any, error) {
		return m.Mutator.Mark(ctx, l, req, false)
	}))
	mux.Handle("POST "+wire.PathSectionCreate, mutation(m, m.Mutator.SectionCreate))
	mux.Handle("POST "+wire.PathSectionRename, mutation(m, m.Mutator.SectionRename))
	mux.Handle("POST "+wire.PathSectionDelete, mutation(m, m.Mutator.SectionDelete))
	mux.Handle("POST "+wire.PathSectionMove, mutation(m, m.Mutator.SectionMove))
	mux.Handle("POST "+wire.PathSectionAdd, mutation(m, func(ctx context.Context, l mutate.Login, req wire.SectionChannelsRequest) (any, error) {
		return m.Mutator.SectionChannels(ctx, l, req, true)
	}))
	mux.Handle("POST "+wire.PathSectionRemove, mutation(m, func(ctx context.Context, l mutate.Login, req wire.SectionChannelsRequest) (any, error) {
		return m.Mutator.SectionChannels(ctx, l, req, false)
	}))
}
