package httpapi

import (
	"encoding/json"
	"net/http"
	"net/url"

	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/session"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// smokeMethods are the Slack methods the smoke harness may call raw, to make
// fixtures that no command makes yet.
var smokeMethods = map[string]slackapi.Mode{
	"conversations.create":    slackapi.Mutation,
	"conversations.join":      slackapi.Mutation,
	"conversations.leave":     slackapi.Mutation,
	"conversations.archive":   slackapi.Mutation,
	"conversations.unarchive": slackapi.Mutation,
	"chat.postMessage":        slackapi.Mutation,
	"chat.update":             slackapi.Mutation,
	"chat.delete":             slackapi.Mutation,
	"conversations.rename":    slackapi.Mutation,
	"reactions.add":           slackapi.Mutation,
	"reactions.remove":        slackapi.Mutation,
	"files.delete":            slackapi.Mutation,
	"conversations.history":   slackapi.Read,
	"client.getWebSocketURL":  slackapi.Read,
}

// SmokeFeed is the smoke side of the logins' live feeds.
type SmokeFeed interface {
	// DropFeed ends a login's live feed connection; false when not live.
	DropFeed(rt *session.Runtime) bool
	// FeedFrames returns the raw frames a login's feed kept.
	FeedFrames(rt *session.Runtime) []json.RawMessage
}

// SmokeRoutes registers the smoke-only endpoints. The daemon calls it only
// under a smoke root.
func SmokeRoutes(mux *http.ServeMux, sessions *session.Manager, feed SmokeFeed) {
	mux.Handle("POST "+wire.PathSmokeCall, sessions.Consented(func(w http.ResponseWriter, r *http.Request, rt *session.Runtime, _ store.Scope) {
		smokeCall(w, r, rt)
	}))
	mux.Handle("POST "+wire.PathSmokeFeedDrop, sessions.Route(func(w http.ResponseWriter, _ *http.Request, rt *session.Runtime) {
		wire.WriteJSON(w, http.StatusOK, wire.SmokeFeedDrop{Dropped: feed.DropFeed(rt)})
	}))
	mux.Handle("GET "+wire.PathSmokeFeedFrames, sessions.Route(func(w http.ResponseWriter, _ *http.Request, rt *session.Runtime) {
		wire.WriteJSON(w, http.StatusOK, wire.SmokeFeedFrames{Frames: feed.FeedFrames(rt)})
	}))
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
