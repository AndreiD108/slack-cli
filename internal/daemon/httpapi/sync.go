package httpapi

import (
	"context"
	"net/http"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

// Sync serves the synchronization endpoints.
type Sync struct {
	// Status reports every login, or the named one; an unknown name is
	// not_found.
	Status func(ctx context.Context, login string) (wire.SyncStatus, error)
}

// Routes registers the sync endpoints on mux.
func (s *Sync) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET "+wire.PathSyncStatus, s.status)
}

func (s *Sync) status(w http.ResponseWriter, r *http.Request) {
	reply, err := s.Status(r.Context(), r.URL.Query().Get("login"))
	if err != nil {
		wire.WriteError(w, err)
		return
	}
	wire.WriteJSON(w, http.StatusOK, reply)
}
