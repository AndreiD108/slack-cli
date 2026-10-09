package httpapi

import (
	"encoding/json"
	"net/http"
	"net/url"

	"github.com/AndreiD108/slack-cli/internal/consent"
	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/session"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
)

// smokeMethods are the Slack methods the smoke harness may call raw, to make
// fixtures that no command makes yet.
var smokeMethods = map[string]slackapi.Mode{
	"conversations.create":  slackapi.Mutation,
	"conversations.join":    slackapi.Mutation,
	"conversations.leave":   slackapi.Mutation,
	"conversations.archive": slackapi.Mutation,
	"chat.postMessage":      slackapi.Mutation,
	"conversations.history": slackapi.Read,
}

// SmokeRoutes registers the smoke-only endpoints. The daemon calls it only
// under a smoke root.
func SmokeRoutes(mux *http.ServeMux, sessions *session.Manager) {
	mux.Handle("GET "+wire.PathSmokeBootstrap, sessions.Route(smokeBootstrap))
	mux.Handle("POST "+wire.PathSmokeCall, consent.Require(sessions, session.LoginOf, sessions.Route(smokeCall)))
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

func smokeCall(w http.ResponseWriter, r *http.Request, rt *session.Runtime) {
	var req wire.SmokeCall
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil {
		wire.WriteError(w, failure.New(failure.Usage, "smoke call body is not {method, params}",
			"send a JSON body with a method and string params"))
		return
	}
	mode, ok := smokeMethods[req.Method]
	if !ok {
		wire.WriteError(w, failure.New(failure.Usage, "method "+req.Method+" is not on the smoke allow-list",
			"call one of the methods in httpapi.smokeMethods, or add it there"))
		return
	}
	params := url.Values{}
	for k, v := range req.Params {
		params.Set(k, v)
	}
	raw, err := rt.Client().Call(r.Context(), req.Method, mode, params)
	if err != nil {
		wire.WriteError(w, err)
		return
	}
	wire.WriteJSON(w, http.StatusOK, raw)
}
