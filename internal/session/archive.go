package session

import (
	"context"
	"errors"
	"fmt"

	"github.com/AndreiD108/slack-cli/internal/auth"
	"github.com/AndreiD108/slack-cli/internal/config"
	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// bind claims the login's team in the store. The returned failure blocks the
// login: its services do not start and its commands report it.
func (m *Manager) bind(ctx context.Context, l *auth.Login) error {
	err := m.opts.Store.Bind(ctx, store.Binding{
		TeamID: l.TeamID, Host: l.Workspace, TeamName: l.TeamName,
		Login: l.Name, UserID: l.UserID, Generation: l.Generation,
	})
	var conflict *store.BindingConflictError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &conflict):
		m.opts.Log.Warn("login not started: its workspace archive belongs to another user",
			"login", l.Name, "team", l.TeamID, "bound_user", conflict.BoundUserID, "user", l.UserID)
		return failure.New(failure.Auth,
			fmt.Sprintf("login %q is user %s, but the local archive of %s belongs to user %s (login %q); the daemon does not sync or read it for %q",
				l.Name, l.UserID, l.Workspace, conflict.BoundUserID, conflict.BoundLogin, l.Name),
			fmt.Sprintf("run `slack-cli auth remove %s --purge-workspace` to delete that archive; %q then syncs from scratch", l.Name, l.Name)).
			WithDetails(map[string]any{"login": l.Name, "team_id": l.TeamID, "bound_user_id": conflict.BoundUserID})
	default:
		m.opts.Log.Error("cannot bind the login to the archive", "login", l.Name, "error", err)
		return failure.Wrap(failure.Internal,
			fmt.Sprintf("the daemon could not record login %q in its archive", l.Name),
			"check the daemon log; "+config.RestartStep(), err)
	}
}

// Maintain stops every login's services and waits for them, runs fn, then
// reloads so they start again, also when fn fails. The run outlives a
// dropped client.
func (m *Manager) Maintain(ctx context.Context, fn func(context.Context) error) error {
	ctx = context.WithoutCancel(ctx)
	m.reloadMu.Lock()
	defer m.reloadMu.Unlock()
	m.mu.Lock()
	halting := make([]<-chan struct{}, 0, len(m.runtimes))
	for _, rt := range m.runtimes {
		halting = append(halting, rt.halt())
	}
	m.mu.Unlock()
	for _, done := range halting {
		<-done
	}
	err := fn(ctx)
	if _, rerr := m.reloadLocked(ctx); rerr != nil && err == nil {
		err = rerr
	}
	return err
}

// Purged reports a workspace purge.
type Purged struct {
	Login     string
	TeamID    string
	Workspace string
	Deleted   map[string]int64 // rows per table before the delete
	Revision  uint64           // registry revision the daemon reloaded after it
}

// PurgeWorkspace deletes every stored row of the named login's team,
// binding included, then reloads so the login binds the team afresh and
// starts. The login's services stop first so nothing writes during the
// purge. It works for a blocked or expired login; it never contacts Slack.
func (m *Manager) PurgeWorkspace(ctx context.Context, name string) (Purged, error) {
	// The purge and the reload after it outlive a dropped client: stopped
	// services must start again.
	ctx = context.WithoutCancel(ctx)
	m.reloadMu.Lock()
	defer m.reloadMu.Unlock()
	m.mu.Lock()
	rt, loadErr := m.runtimes[name], m.loadErr
	m.mu.Unlock()
	if loadErr != nil {
		return Purged{}, loadErr
	}
	if rt == nil {
		return Purged{}, auth.UnknownLogin(name)
	}
	<-rt.halt()
	deleted, err := m.opts.Store.Purge(ctx, rt.teamID)
	revision, rerr := m.reloadLocked(ctx)
	if err != nil {
		return Purged{}, err
	}
	if rerr != nil {
		return Purged{}, rerr
	}
	m.opts.Log.Info("workspace archive purged", "login", name, "team", rt.teamID)
	return Purged{Login: name, TeamID: rt.teamID, Workspace: rt.workspace, Deleted: deleted, Revision: revision}, nil
}
