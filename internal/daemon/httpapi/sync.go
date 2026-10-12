package httpapi

import (
	"context"
	"net/http"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/session"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// Sync serves the synchronization endpoints.
type Sync struct {
	// Status reports every login, or the named one; an unknown name is
	// not_found.
	Status func(ctx context.Context, login string) (wire.SyncStatus, error)
	// Consented resolves the login and checks its consent code.
	Consented func(func(http.ResponseWriter, *http.Request, *session.Runtime, store.Scope)) http.Handler
	// Purge purges the login's archive older than its history cutoffs.
	Purge func(ctx context.Context, rt *session.Runtime, scope store.Scope) (wire.SyncPurge, error)
}

// Routes registers the sync endpoints on mux.
func (s *Sync) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET "+wire.PathSyncStatus, s.status)
	mux.Handle("POST "+wire.PathSyncPurge, s.Consented(s.purge))
}

func (s *Sync) purge(w http.ResponseWriter, r *http.Request, rt *session.Runtime, scope store.Scope) {
	reply, err := s.Purge(r.Context(), rt, scope)
	if err != nil {
		wire.WriteError(w, err)
		return
	}
	wire.WriteJSON(w, http.StatusOK, reply)
}

func (s *Sync) status(w http.ResponseWriter, r *http.Request) {
	reply, err := s.Status(r.Context(), r.URL.Query().Get("login"))
	if err != nil {
		wire.WriteError(w, err)
		return
	}
	wire.WriteJSON(w, http.StatusOK, reply)
}
