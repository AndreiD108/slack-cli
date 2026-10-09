// Package vector is the optional semantic leg of search: chunk vectors in
// a Postgres pgvector database, filled from the store's embed backlog by
// a worker, guarded by an embedder compatibility gate, and queried by the
// dense retrieval leg. Both dependencies are soft: when either is absent,
// search stays keyword-only and says why.
package vector

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"

	"github.com/AndreiD108/slack-cli/internal/config"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/search/embed"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// Addon owns the vector index of one archive. A nil *Addon is the addon
// turned off.
type Addon struct {
	cfg   config.Vector
	src   *source
	embed *embed.Client
	log   *slog.Logger
	// open connects and bootstraps the index; tests replace it.
	open func(ctx context.Context, archive string) (index, error)

	mu        sync.Mutex
	idx       index
	conn      *Unavailable // why the database cannot be used; nil once connected
	dimension bool         // the embedder's vector size differs from the schema: stopped
	gen       int          // current embedding generation; 0 before the gate first passed
	epoch     uint64       // embedder epoch the gate validated gen under
	validated bool
	changed   bool                 // embedder_changed: a reset(all) from a generation advance is draining
	canary    map[string][]float32 // validated vectors of the first sentinel, per mode
	fault     *Unavailable         // last vector database failure; cleared by a later success
}

// New returns the addon for cfg, or nil when it is not configured.
func New(cfg config.Vector, st *store.Store, log *slog.Logger) *Addon {
	if !cfg.Enabled() {
		return nil
	}
	a := &Addon{cfg: cfg, src: &source{store: st}, embed: embed.New(cfg.EmbedSocket), log: log}
	a.open = func(ctx context.Context, archive string) (index, error) { return openPG(ctx, cfg.DSN, archive) }
	if cfg.Problem == "" {
		a.conn = &Unavailable{Reason: wire.SemanticValidating, Message: "the vector addon is starting: " +
			"connecting to its database and checking the embedder; retry in a few seconds"}
	}
	return a
}

// Unavailable says why the dense leg cannot run.
type Unavailable struct {
	Reason  string // wire.Semantic*
	Message string
}

func (u *Unavailable) Error() string { return u.Reason + ": " + u.Message }

// unavailable returns why the dense leg cannot run now, or nil. epoch is
// the embedder epoch the caller may use the validated generation under.
func (a *Addon) unavailable() (*Unavailable, int, uint64) {
	if a.cfg.Problem != "" {
		return &Unavailable{Reason: wire.SemanticConfig, Message: a.cfg.Problem}, 0, 0
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.dimension {
		return &Unavailable{Reason: wire.SemanticEmbedderDimension, Message: fmt.Sprintf(
			"the embedder's vectors are not %d values long, so they do not fit the vector schema; "+
				"point %s at a %d-value embedder, or migrate the vector database by hand, then restart the daemon",
			embed.Dim, config.EnvEmbedSocket, embed.Dim)}, 0, 0
	}
	if a.conn != nil {
		return a.conn, 0, 0
	}
	epoch, ready := a.embed.State()
	if !ready && epoch > 0 {
		return &Unavailable{Reason: wire.SemanticEmbedderUnavailable, Message: fmt.Sprintf(
			"the embedder at %s does not answer; start it, the daemon retries on its own",
			a.cfg.EmbedSocket)}, 0, 0
	}
	if !a.validated || a.epoch != epoch {
		return &Unavailable{Reason: wire.SemanticValidating, Message: "the embedder is being checked " +
			"against the stored sentinel vectors; retry in a few seconds"}, 0, 0
	}
	return nil, a.gen, a.epoch
}

// gate returns the generation and epoch writes may use, or false while the
// gate is not validated for the embedder's current epoch.
func (a *Addon) gate() (int, uint64, bool) {
	u, gen, epoch := a.unavailable()
	return gen, epoch, u == nil
}

// Health reports the addon for GET /v1/health.
func (a *Addon) Health(ctx context.Context) wire.VectorHealth {
	if a == nil {
		return wire.VectorHealth{State: wire.VectorOff}
	}
	h := wire.VectorHealth{State: wire.VectorDegraded}
	depth, pending, err := a.src.depth(ctx)
	if err != nil {
		h.Reason, h.Message = wire.SemanticDatabaseUnavailable, "cannot read the embed backlog: "+err.Error()
		return h
	}
	h.Backlog = depth
	u, gen, _ := a.unavailable()
	h.Generation = gen
	a.mu.Lock()
	changed, fault := a.changed, a.fault
	a.mu.Unlock()
	switch {
	case u != nil:
		h.Reason, h.Message = u.Reason, u.Message
	case fault != nil:
		h.Reason, h.Message = fault.Reason, fault.Message
	case changed:
		h.Reason, h.Message = wire.SemanticEmbedderChanged, "the embedder changed; the vector index is being "+
			"rebuilt and semantic results are partial until the backlog drains"
	case depth > 0 || pending:
		h.Reason, h.Message = wire.VectorCatchingUp, "chunks are waiting to be indexed or embedded; "+
			"semantic results miss them until the backlog drains"
	default:
		h.State = wire.VectorReady
	}
	return h
}

func (a *Addon) setConn(u *Unavailable) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.conn = u
}

func (a *Addon) index() index {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.idx
}

// queryFailure maps a query-time failure to the reason search reports.
func (a *Addon) queryFailure(err error) *Unavailable {
	var u *Unavailable
	switch {
	case errors.As(err, &u):
		return u
	case errors.Is(err, embed.ErrDimension):
		a.mu.Lock()
		a.dimension = true
		a.mu.Unlock()
		u, _, _ := a.unavailable()
		return u
	case errors.Is(err, embed.ErrUnavailable), errors.Is(err, embed.ErrInvalid):
		return &Unavailable{Reason: wire.SemanticEmbedderUnavailable, Message: "the embedder failed on the query: " + err.Error()}
	case errors.Is(err, errCanary):
		return &Unavailable{Reason: wire.SemanticValidating, Message: "the embedder changed; it is being checked " +
			"against the stored sentinel vectors; retry in a few seconds"}
	default:
		a.noteDB(err)
		return &Unavailable{Reason: wire.SemanticDatabaseUnavailable, Message: "the vector query failed: " + redact(err)}
	}
}

// noteDB keeps a vector database failure for Health; any other outcome of
// a step or query that reached the database clears it.
func (a *Addon) noteDB(err error) {
	var db dbError
	a.mu.Lock()
	defer a.mu.Unlock()
	switch {
	case errors.As(err, &db):
		a.fault = &Unavailable{Reason: wire.SemanticDatabaseUnavailable, Message: fmt.Sprintf(
			"the vector database failed (%s); check that Postgres is running, the daemon retries on its own", redact(err))}
	case err == nil:
		a.fault = nil
	}
}

func (a *Addon) faulted() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.fault != nil
}

// Result is the dense leg's answer. Changed reports that an embedder change
// is still being rebuilt, so the leg sees only part of the index.
type Result struct {
	Hits    []Hit
	Changed bool
}

// Dense embeds q.Text and returns the nearest chunks of the validated
// generation. Errors are *Unavailable.
func (a *Addon) Dense(ctx context.Context, q Query) (Result, error) {
	u, gen, epoch := a.unavailable()
	if u != nil {
		return Result{}, u
	}
	return a.denseAt(ctx, q, gen, epoch)
}

// denseAt is Dense under the generation and epoch the caller captured.
func (a *Addon) denseAt(ctx context.Context, q Query, gen int, epoch uint64) (Result, error) {
	vecs, err := a.embedChecked(ctx, []string{q.Text}, modeQuery, gen)
	if err != nil {
		return Result{}, a.queryFailure(err)
	}
	vec := vecs[0]
	if now, _ := a.embed.State(); now != epoch {
		// The embedder went away and came back during the call: its vector
		// may come from another model.
		u, _, _ := a.unavailable()
		if u == nil {
			u = &Unavailable{Reason: wire.SemanticValidating, Message: "the embedder restarted; retry in a few seconds"}
		}
		return Result{}, u
	}
	hits, err := a.index().Dense(ctx, gen, q, vec)
	if err != nil {
		return Result{}, a.queryFailure(err)
	}
	a.noteDB(nil)
	a.mu.Lock()
	changed := a.changed
	a.mu.Unlock()
	return Result{Hits: hits, Changed: changed}, nil
}
