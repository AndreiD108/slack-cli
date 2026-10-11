package httpapi

import (
	"encoding/json"
	"io"
	"net/http"

	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/inbox"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/session"
)

// Inboxes serves local subscription management without Slack mutation consent.
type Inboxes struct {
	Route   func(func(http.ResponseWriter, *http.Request, *session.Runtime)) http.Handler
	Service *inbox.Service
}

// Routes registers identity-scoped management endpoints.
func (h *Inboxes) Routes(mux *http.ServeMux) {
	for _, route := range []struct{ method, path, op string }{
		{"GET", wire.InboxListPath, "list"},
		{"GET", wire.InboxGetPath, "get"},
		{"POST", wire.InboxCreatePath, "create"},
		{"POST", wire.InboxUpdatePath, "update"},
		{"POST", wire.InboxResetPath, "reset"},
		{"POST", wire.InboxDeletePath, "delete"},
	} {
		mux.Handle(route.method+" "+route.path, h.Route(func(w http.ResponseWriter, r *http.Request, rt *session.Runtime) {
			q := wire.InboxRequest{Name: r.URL.Query().Get("name")}
			if route.method == "POST" {
				dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
				dec.DisallowUnknownFields()
				err := dec.Decode(&q)
				if err == nil {
					var extra any
					if dec.Decode(&extra) != io.EOF {
						err = io.ErrUnexpectedEOF
					}
				}
				if err != nil {
					wire.WriteError(w, failure.New(failure.Usage, "invalid inbox request", "see `slack-cli inbox --help` and send one management request"))
					return
				}
			}
			reply, err := h.Service.Manage(r.Context(), rt.Scope(), rt.UserID(), route.op, q)
			if err != nil {
				wire.WriteError(w, err)
				return
			}
			wire.WriteJSON(w, http.StatusOK, reply)
		}))
	}
}
