package httpapi

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

// Workspaces serves the local archive endpoints.
type Workspaces struct {
	// Purge deletes the archive of the named login's workspace. Local only:
	// it takes no consent code.
	Purge func(ctx context.Context, login string) (wire.WorkspacePurge, error)
}

// Routes registers the workspace endpoints on mux.
func (ws *Workspaces) Routes(mux *http.ServeMux) {
	mux.HandleFunc("POST "+wire.PathWorkspacePurge, ws.purge)
}

func (ws *Workspaces) purge(w http.ResponseWriter, r *http.Request) {
	var req wire.WorkspacePurgeRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil || req.Login == "" {
		wire.WriteError(w, failure.New(failure.Usage, "purge request needs a login name",
			"run `slack-cli auth remove <login> --purge-workspace` with a login from `slack-cli auth list`"))
		return
	}
	reply, err := ws.Purge(r.Context(), req.Login)
	if err != nil {
		wire.WriteError(w, err)
		return
	}
	wire.WriteJSON(w, http.StatusOK, reply)
}
