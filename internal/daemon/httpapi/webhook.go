package httpapi

import (
	"encoding/json"
	"io"
	"net/http"

	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/session"
	"github.com/AndreiD108/slack-cli/internal/store"
)

func (h *Inboxes) webhookRoutes(mux *http.ServeMux) {
	for _, op := range []string{"set", "remove", "pause", "resume"} {
		handler := func(w http.ResponseWriter, r *http.Request, rt *session.Runtime, scope store.Scope) {
			var q wire.InboxWebhookRequest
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
				wire.WriteError(w, failure.New(failure.Usage, "invalid webhook request", "see `slack-cli inbox webhook "+op+" --help`"))
				return
			}
			reply, err := h.Service.ConfigureWebhook(r.Context(), scope, rt.UserID(), op, q)
			if err != nil {
				wire.WriteError(w, err)
				return
			}
			wire.WriteJSON(w, http.StatusOK, reply)
		}
		var route http.Handler
		if op == "set" {
			route = h.Consented(handler)
		} else {
			route = h.Route(func(w http.ResponseWriter, r *http.Request, rt *session.Runtime) { handler(w, r, rt, rt.Scope()) })
		}
		mux.Handle("POST "+wire.InboxWebhookPath+op, route)
	}
}
