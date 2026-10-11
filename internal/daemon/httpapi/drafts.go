package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"

	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/mutate"
	"github.com/AndreiD108/slack-cli/internal/reads"
	"github.com/AndreiD108/slack-cli/internal/session"
)

func (c *Content) draftRoutes(mux *http.ServeMux) {
	mux.Handle("GET "+wire.PathDraftsList, serve(c, func(ctx context.Context, s reads.Scope, v url.Values) (any, error) {
		q, err := wire.ParseDraftsQuery(v)
		if err != nil {
			return nil, err
		}
		return c.Reads.Drafts(ctx, s, q)
	}))
	mux.Handle("GET "+wire.PathDraftGet, serve(c, func(ctx context.Context, s reads.Scope, v url.Values) (any, error) {
		return c.Reads.Draft(ctx, s, v.Get("id"))
	}))
}

// Drafts serves only consent-free ordinary draft management. Scheduled writes
// and publication do not belong on this route wrapper.
type Drafts struct {
	Route   func(func(http.ResponseWriter, *http.Request, *session.Runtime)) http.Handler
	Mutator *mutate.Mutator
	Scope   func(*session.Runtime) reads.Scope
}

// Routes registers ordinary draft writes separately from consented mutations.
func (d *Drafts) Routes(mux *http.ServeMux) {
	mux.Handle("POST "+wire.PathDraftCreate, draftMutation(d, d.Mutator.CreateDraft))
	mux.Handle("POST "+wire.PathDraftEdit, draftMutation(d, d.Mutator.EditDraft))
	mux.Handle("POST "+wire.PathDraftDelete, draftMutation(d, d.Mutator.DeleteDraft))
}

func draftMutation[T any](d *Drafts, run func(context.Context, mutate.Login, T) (any, error)) http.Handler {
	return d.Route(func(w http.ResponseWriter, r *http.Request, rt *session.Runtime) {
		scope := rt.Scope()
		var req T
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxMutationBody)).Decode(&req); err != nil {
			wire.WriteError(w, failure.New(failure.Usage, "draft request does not decode", "rerun with the installed slack-cli"))
			return
		}
		readScope := d.Scope(rt)
		readScope.UserID = rt.UserID()
		readScope.Login = rt.Name()
		login := mutate.Login{Name: rt.Name(), Workspace: rt.Workspace(), UserID: rt.UserID(), Scope: scope, Reads: readScope, Slack: rt.Client()}
		reply, err := run(r.Context(), login, req)
		if err != nil {
			wire.WriteError(w, err)
			return
		}
		wire.WriteJSON(w, http.StatusOK, reply)
	})
}
