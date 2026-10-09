package command

import (
	"context"

	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/client"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

// DaemonReload reports whether the daemon picked up a registry write.
type DaemonReload struct {
	Reloaded bool   `json:"reloaded"`
	Revision uint64 `json:"revision,omitempty"`
	Note     string `json:"note,omitempty"`
	NextStep string `json:"next_step,omitempty"`
}

// Reload asks the daemon to re-read the registry. The registry write has
// already succeeded, so a daemon problem is reported, not failed.
func Reload(ctx context.Context, daemon func() (*client.Client, error)) DaemonReload {
	c, err := daemon()
	if err == nil {
		var reply wire.Reload
		if reply, err = c.Reload(ctx); err == nil {
			return DaemonReload{Reloaded: true, Revision: reply.Revision}
		}
	}
	f := failure.From(err)
	return DaemonReload{
		Note:     "the registry is saved; the daemon did not reload it (" + f.Message + "); a daemon loads the registry when it starts",
		NextStep: f.NextStep,
	}
}
