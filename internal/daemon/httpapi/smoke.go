package httpapi

import (
	"net/http"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/session"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
)

// SmokeRoutes registers the smoke-only endpoints. The daemon calls it only
// under a smoke root.
func SmokeRoutes(mux *http.ServeMux, sessions *session.Manager) {
	mux.Handle("GET "+wire.PathSmokeBootstrap, sessions.Route(smokeBootstrap))
}

func smokeBootstrap(w http.ResponseWriter, r *http.Request, rt *session.Runtime) {
	ctx := r.Context()
	c := rt.Client()
	var reply wire.SmokeBootstrap
	at, err := c.AuthTest(ctx)
	if err != nil {
		wire.WriteError(w, err)
		return
	}
	reply.AuthTest = at.Raw
	for page, err := range c.ConversationsListPages(ctx, slackapi.ConversationsParams{}) {
		if err != nil {
			wire.WriteError(w, err)
			return
		}
		reply.Conversations = append(reply.Conversations, page.Raw)
	}
	for page, err := range c.UsersListPages(ctx, 0, "") {
		if err != nil {
			wire.WriteError(w, err)
			return
		}
		reply.Users = append(reply.Users, page.Raw)
	}
	wire.WriteJSON(w, http.StatusOK, reply)
}
