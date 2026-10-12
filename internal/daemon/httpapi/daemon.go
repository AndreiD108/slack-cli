package httpapi

import (
	"context"
	"net/http"
	"time"

	"github.com/AndreiD108/slack-cli/internal/ipc"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

// Lifecycle serves the daemon lifecycle endpoints.
type Lifecycle struct {
	Version string
	Started time.Time
	// Reload re-reads the login registry and returns its revision. It must
	// be idempotent.
	Reload func(context.Context) (uint64, error)
	// Vector reports the vector addon; nil reports it off.
	Vector func(context.Context) wire.VectorHealth
	// Purging reports an archive purge in progress; nil reports none.
	Purging func() bool
}

// Routes registers the lifecycle endpoints on mux.
func (l *Lifecycle) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET "+wire.PathHealth, l.health)
	mux.HandleFunc("POST "+wire.PathReload, l.reload)
}

func (l *Lifecycle) health(w http.ResponseWriter, r *http.Request) {
	vector := wire.VectorHealth{State: wire.VectorOff}
	if l.Vector != nil {
		vector = l.Vector(r.Context())
	}
	wire.WriteJSON(w, http.StatusOK, wire.Health{
		Version:       l.Version,
		Protocol:      ipc.Protocol,
		StartedAt:     l.Started.UTC(),
		UptimeSeconds: int64(time.Since(l.Started).Seconds()),
		Vector:        vector,
		Purging:       l.Purging != nil && l.Purging(),
	})
}

func (l *Lifecycle) reload(w http.ResponseWriter, r *http.Request) {
	revision, err := l.Reload(r.Context())
	if err != nil {
		wire.WriteError(w, err)
		return
	}
	wire.WriteJSON(w, http.StatusOK, wire.Reload{Revision: revision})
}
