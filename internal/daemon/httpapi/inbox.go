package httpapi

import (
	"encoding/json"
	"io"
	"net/http"

	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/inbox"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/reads"
	"github.com/AndreiD108/slack-cli/internal/session"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// Inboxes serves local subscription management without Slack mutation consent.
type Inboxes struct {
	Route func(func(http.ResponseWriter, *http.Request, *session.Runtime)) http.Handler
	// Read resolves the login for read and ack, admitting an expired one;
	// session.Manager.ReadRoute.
	Read      func(func(http.ResponseWriter, *http.Request, *session.Runtime)) http.Handler
	Consented func(func(http.ResponseWriter, *http.Request, *session.Runtime, store.Scope)) http.Handler
	Service   *inbox.Service
	Reads     *reads.Reader
	Scope     func(*session.Runtime) reads.Scope
}

func (h *Inboxes) call(r *http.Request, rt *session.Runtime, op string, q wire.InboxRequest) (any, error) {
	if err := inbox.Validate(op, q); err != nil {
		return nil, err
	}
	switch op {
	case "ack":
		return h.Service.Acknowledge(r.Context(), rt.Scope(), rt.UserID(), q.Name, q.Cursor)
	case "read":
		if q.Limit == 0 {
			q.Limit = 100
		}
		batch, err := h.Service.Collect(r.Context(), rt.Scope(), rt.UserID(), q.Name, q.Limit)
		if err != nil {
			return nil, err
		}
		reply := wire.InboxBatch{Name: q.Name, Items: []wire.InboxEvent{}}
		if batch == nil {
			reply.Freshness, err = h.Reads.Present(r.Context(), h.Scope(rt))
			return reply, err
		}
		reply.BatchID, reply.AckCursor = batch.ID, batch.AckCursor
		reply.Items, reply.Freshness, err = h.Reads.JournalEvents(r.Context(), h.Scope(rt), batch.Start.JournalIdentity, batch.Entries)
		return reply, err
	default:
		return h.Service.Manage(r.Context(), rt.Scope(), rt.UserID(), op, q)
	}
}

// Routes registers identity-scoped management endpoints.
func (h *Inboxes) Routes(mux *http.ServeMux) {
	h.webhookRoutes(mux)
	for _, route := range []struct{ method, path, op string }{
		{"GET", wire.InboxListPath, "list"},
		{"GET", wire.InboxGetPath, "get"},
		{"POST", wire.InboxCreatePath, "create"},
		{"POST", wire.InboxUpdatePath, "update"},
		{"POST", wire.InboxResetPath, "reset"},
		{"POST", wire.InboxDeletePath, "delete"},
		{"POST", wire.InboxReadPath, "read"},
		{"POST", wire.InboxAckPath, "ack"},
	} {
		resolve := h.Route
		if route.op == "read" || route.op == "ack" {
			resolve = h.Read
		}
		mux.Handle(route.method+" "+route.path, resolve(func(w http.ResponseWriter, r *http.Request, rt *session.Runtime) {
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
					wire.WriteError(w, failure.New(failure.Usage, "invalid inbox request", "see `slack-cli inbox --help`"))
					return
				}
			}
			reply, err := h.call(r, rt, route.op, q)
			if err != nil {
				wire.WriteError(w, err)
				return
			}
			wire.WriteJSON(w, http.StatusOK, reply)
		}))
	}
}
