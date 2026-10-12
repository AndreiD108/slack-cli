package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/AndreiD108/slack-cli/internal/store/attempts"

	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/mutate"
	"github.com/AndreiD108/slack-cli/internal/reads"
	"github.com/AndreiD108/slack-cli/internal/session"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// maxMutationBody caps a mutation request; blocks are the largest part.
const maxMutationBody = 1 << 20

// Mutations serves the routes that change Slack, each behind consent, and
// the attempts read.
type Mutations struct {
	// Consented resolves the login and verifies consent; session.Manager.Consented.
	Consented func(func(http.ResponseWriter, *http.Request, *session.Runtime, store.Scope)) http.Handler
	Mutator   *mutate.Mutator
	// Scope gives the read scope of a login, for resolving names.
	Scope func(*session.Runtime) reads.Scope
}

// Routes registers the mutation endpoints and attempts get on mux.
func (m *Mutations) Routes(mux *http.ServeMux) {
	mux.Handle("POST "+wire.PathMessageSend, mutation(m, func(ctx context.Context, l mutate.Login, req wire.MessageSendRequest) (any, error) {
		if req.ThreadTS != "" {
			return nil, failure.New(failure.Usage, "send posts top-level messages", "reply in a thread with `slack-cli messages reply`")
		}
		return m.Mutator.Send(ctx, l, req)
	}))
	mux.Handle("POST "+wire.PathMessageReply, mutation(m, func(ctx context.Context, l mutate.Login, req wire.MessageSendRequest) (any, error) {
		if req.ThreadTS == "" {
			return nil, failure.New(failure.Usage, "reply needs the thread's parent ts", "pass the parent's ts as the second argument")
		}
		return m.Mutator.Send(ctx, l, req)
	}))
	mux.Handle("POST "+wire.PathMessageEdit, mutation(m, m.Mutator.Edit))
	mux.Handle("POST "+wire.PathMessageDelete, mutation(m, m.Mutator.Delete))
	mux.Handle("POST "+wire.PathReactionAdd, mutation(m, func(ctx context.Context, l mutate.Login, req wire.ReactionRequest) (any, error) {
		return m.Mutator.React(ctx, l, req, true)
	}))
	mux.Handle("POST "+wire.PathReactionRemove, mutation(m, func(ctx context.Context, l mutate.Login, req wire.ReactionRequest) (any, error) {
		return m.Mutator.React(ctx, l, req, false)
	}))
	mux.Handle("POST "+wire.PathConversationOpen, mutation(m, m.Mutator.Open))
	mux.Handle("POST "+wire.PathConversationJoin, mutation(m, func(ctx context.Context, l mutate.Login, req wire.ConversationTarget) (any, error) {
		return m.Mutator.SetMember(ctx, l, req, true)
	}))
	mux.Handle("POST "+wire.PathConversationLeave, mutation(m, func(ctx context.Context, l mutate.Login, req wire.ConversationTarget) (any, error) {
		return m.Mutator.SetMember(ctx, l, req, false)
	}))
	mux.HandleFunc("GET "+wire.PathAttemptGet, m.attempt)
	m.personalRoutes(mux)
	mux.Handle("POST "+wire.PathDraftSend, mutation(m, m.Mutator.SendDraft))
	mux.Handle("POST "+wire.PathDraftSchedule, mutation(m, m.Mutator.ScheduleDraft))
	mux.Handle("POST "+wire.PathDraftEditConsented, mutation(m, m.Mutator.EditDraftConsented))
	mux.Handle("POST "+wire.PathDraftDeleteConsented, mutation(m, m.Mutator.DeleteDraftConsented))
}

// mutation decodes a T body after consent and runs it for the verified login.
func mutation[T any](m *Mutations, run func(context.Context, mutate.Login, T) (any, error)) http.Handler {
	return m.Consented(func(w http.ResponseWriter, r *http.Request, rt *session.Runtime, scope store.Scope) {
		var req T
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxMutationBody)).Decode(&req); err != nil {
			wire.WriteError(w, failure.New(failure.Usage, "mutation body does not decode: "+err.Error(),
				"the CLI and daemon builds may differ; rerun with the installed slack-cli"))
			return
		}
		l := mutate.Login{
			Name: rt.Name(), Workspace: rt.Workspace(), UserID: rt.UserID(),
			Scope: scope, Reads: m.Scope(rt), Slack: rt.Client(),
		}
		reply, err := run(r.Context(), l, req)
		if err != nil {
			wire.WriteError(w, err)
			return
		}
		wire.WriteJSON(w, http.StatusOK, reply)
	})
}

func (m *Mutations) attempt(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	a, err := attempts.Get(m.Mutator.Store, r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		wire.WriteError(w, failure.New(failure.NotFound, fmt.Sprintf("no attempt %q is recorded", id),
			"pass the attempt_id from a mutation's reply or error details; attempts of a purged workspace are gone"))
		return
	}
	if err != nil {
		wire.WriteError(w, err)
		return
	}
	uploads := make([]wire.AttemptUpload, len(a.Uploads))
	for i, u := range a.Uploads {
		uploads[i] = wire.AttemptUpload{ID: u.ID, Title: u.Title, Stage: u.Stage}
	}
	wire.WriteJSON(w, http.StatusOK, wire.AttemptReply{Attempt: wire.Attempt{
		ID: a.ID, Login: a.Login, Operation: a.Operation, Target: a.Target, Snapshot: a.Snapshot, State: string(a.State),
		Slack: a.Slack, Result: a.Outcome, CreatedAt: a.CreatedAt.UTC(), UpdatedAt: a.UpdatedAt.UTC(), Uploads: uploads,
	}})
}
