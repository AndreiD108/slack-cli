package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"net/url"

	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/reads"
	"github.com/AndreiD108/slack-cli/internal/search"
	"github.com/AndreiD108/slack-cli/internal/session"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// Content serves the read routes. Each answers from the archive for the
// request's login and never calls Slack.
type Content struct {
	// Route resolves the request's login; session.Manager.Route.
	Route func(func(http.ResponseWriter, *http.Request, *session.Runtime)) http.Handler
	// Read resolves it for reads, admitting an expired login;
	// session.Manager.ReadRoute.
	Read   func(func(http.ResponseWriter, *http.Request, *session.Runtime)) http.Handler
	Reads  *reads.Reader
	Search *search.Searcher
	// Scope gives the read scope of a login: team, workspace, sync facts.
	Scope func(*session.Runtime) reads.Scope
}

// Routes registers the read endpoints on mux.
func (c *Content) Routes(mux *http.ServeMux) {
	mux.Handle("GET "+wire.PathConversations, serve(c, func(ctx context.Context, s reads.Scope, v url.Values) (any, error) {
		q, err := wire.ParseConversationsQuery(v)
		if err != nil {
			return nil, err
		}
		return c.Reads.Conversations(ctx, s, q)
	}))
	mux.Handle("GET "+wire.PathConversationGet, serve(c, func(ctx context.Context, s reads.Scope, v url.Values) (any, error) {
		return c.Reads.Conversation(ctx, s, v.Get("id"))
	}))
	mux.Handle("GET "+wire.PathConversationResolve, serve(c, func(ctx context.Context, s reads.Scope, v url.Values) (any, error) {
		return c.Reads.ResolveConversation(ctx, s, v.Get("q"))
	}))
	mux.Handle("POST "+wire.PathConversationMonitoring, c.Route(c.setMonitoring))
	mux.Handle("GET "+wire.PathMembers, serve(c, func(ctx context.Context, s reads.Scope, v url.Values) (any, error) {
		q, err := wire.ParseMembersQuery(v)
		if err != nil {
			return nil, err
		}
		return c.Reads.Members(ctx, s, q)
	}))
	mux.Handle("GET "+wire.PathMemberGet, serve(c, func(ctx context.Context, s reads.Scope, v url.Values) (any, error) {
		return c.Reads.Member(ctx, s, v.Get("id"))
	}))
	mux.Handle("GET "+wire.PathMemberResolve, serve(c, func(ctx context.Context, s reads.Scope, v url.Values) (any, error) {
		return c.Reads.ResolveMember(ctx, s, v.Get("q"))
	}))
	mux.Handle("GET "+wire.PathMessagesList, serve(c, func(ctx context.Context, s reads.Scope, v url.Values) (any, error) {
		q, err := wire.ParseMessagesQuery(v)
		if err != nil {
			return nil, err
		}
		return c.Reads.ListMessages(ctx, s, q)
	}))
	mux.Handle("GET "+wire.PathMessagesHistory, serve(c, func(ctx context.Context, s reads.Scope, v url.Values) (any, error) {
		q, err := wire.ParseHistoryQuery(v)
		if err != nil {
			return nil, err
		}
		return c.Reads.History(ctx, s, q)
	}))
	mux.Handle("GET "+wire.PathMessageGet, serve(c, func(ctx context.Context, s reads.Scope, v url.Values) (any, error) {
		q, err := wire.ParseMessageQuery(v)
		if err != nil {
			return nil, err
		}
		return c.Reads.Message(ctx, s, q)
	}))
	mux.Handle("GET "+wire.PathMessagesAround, serve(c, func(ctx context.Context, s reads.Scope, v url.Values) (any, error) {
		q, err := wire.ParseAroundQuery(v)
		if err != nil {
			return nil, err
		}
		return c.Reads.Around(ctx, s, q)
	}))
	mux.Handle("GET "+wire.PathThreadReplies, serve(c, func(ctx context.Context, s reads.Scope, v url.Values) (any, error) {
		q, err := wire.ParseRepliesQuery(v)
		if err != nil {
			return nil, err
		}
		return c.Reads.Replies(ctx, s, q)
	}))
	mux.Handle("GET "+wire.PathSearch, serve(c, func(ctx context.Context, s reads.Scope, v url.Values) (any, error) {
		q, err := wire.ParseSearchQuery(v)
		if err != nil {
			return nil, err
		}
		return c.Search.Search(ctx, s, q)
	}))
	c.personalRoutes(mux)
	c.draftRoutes(mux)
}

// setMonitoring stores the login's monitoring override for one conversation
// and replies with the conversation as `conversations get` shows it. The
// setting is local to the archive, so no consent code is needed.
func (c *Content) setMonitoring(w http.ResponseWriter, r *http.Request, rt *session.Runtime) {
	ctx, s, v := r.Context(), c.Scope(rt), r.URL.Query()
	mode := store.Monitoring(v.Get("mode"))
	if !mode.Valid() {
		wire.WriteError(w, failure.New(failure.Usage, fmt.Sprintf("mode %q is not on, off, or auto", v.Get("mode")),
			"pass on, off, or auto as the second argument of `slack-cli conversations monitoring`"))
		return
	}
	conv, err := c.Reads.OneConversation(ctx, s, v.Get("id"))
	if err != nil {
		wire.WriteError(w, err)
		return
	}
	err = c.Reads.Store.WriteTeam(ctx, rt.Scope(), func(tx *store.TeamTx) error {
		_, err := tx.SetMonitoring(conv.ID, mode)
		return err
	})
	if err != nil {
		wire.WriteError(w, err)
		return
	}
	reply, err := c.Reads.Conversation(ctx, s, conv.ID)
	if err != nil {
		wire.WriteError(w, err)
		return
	}
	wire.WriteJSON(w, http.StatusOK, reply)
}

func serve(c *Content, run func(context.Context, reads.Scope, url.Values) (any, error)) http.Handler {
	return c.Read(func(w http.ResponseWriter, r *http.Request, rt *session.Runtime) {
		s := c.Scope(rt)
		s.Login, s.UserID = rt.Name(), rt.UserID()
		reply, err := run(r.Context(), s, r.URL.Query())
		if err != nil {
			wire.WriteError(w, err)
			return
		}
		wire.WriteJSON(w, http.StatusOK, reply)
	})
}
