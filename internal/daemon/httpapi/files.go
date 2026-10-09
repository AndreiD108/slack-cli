package httpapi

import (
	"net/http"

	"github.com/AndreiD108/slack-cli/internal/attach"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/session"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// Files serves file downloads: a read of Slack content, so no consent.
type Files struct {
	// Route resolves the request's login; session.Manager.Route.
	Route func(func(http.ResponseWriter, *http.Request, *session.Runtime)) http.Handler
	Store *store.Store
}

// Routes registers files download on mux. A download can run long, so
// daemon shutdown ends it; the temp file is removed.
func (f *Files) Routes(mux *http.ServeMux) {
	mux.Handle("GET "+wire.PathFileDownload, Streaming(f.Route(func(w http.ResponseWriter, r *http.Request, rt *session.Runtime) {
		l := attach.Login{Name: rt.Name(), Workspace: rt.Workspace(), TeamID: rt.TeamID(), Slack: rt.Client()}
		q := r.URL.Query()
		reply, err := attach.Fetch(r.Context(), f.Store, l, q.Get("id"), q.Get("out"))
		if err != nil {
			wire.WriteError(w, err)
			return
		}
		wire.WriteJSON(w, http.StatusOK, reply)
	})))
}
