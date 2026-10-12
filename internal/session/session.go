// Package session owns every login inside the daemon: it builds a runtime
// per registry login, starts and stops the login's services on enable,
// disable, expiry, removal, and reload, and turns any Slack session
// rejection into the login's expired state.
package session

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"

	"github.com/AndreiD108/slack-cli/internal/auth"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// Options configure a Manager.
type Options struct {
	Auth *auth.Manager
	// Store holds each team's login binding; a login whose team is bound to
	// another user is not started.
	Store *store.Store
	Log   *slog.Logger
	// NewClient builds a login's Slack client; tests point it at a fake.
	// Default slackapi.New.
	NewClient func(slackapi.Options) *slackapi.Client
}

type namedService struct {
	name string
	run  Service
}

// Manager holds the runtimes of every login in the registry.
type Manager struct {
	opts Options
	base context.Context // ends when the daemon stops

	reloadMu sync.Mutex // one reload at a time

	mu            sync.Mutex
	services      []namedService
	localServices []namedService
	runtimes      map[string]*Runtime
	active        string
	revision      uint64
	loadErr       error          // the last reload's failure; Login reports it
	wg            sync.WaitGroup // registry writes after expiry
}

// New builds a Manager whose services live until base ends.
func New(base context.Context, opts Options) *Manager {
	if opts.NewClient == nil {
		opts.NewClient = slackapi.New
	}
	return &Manager{opts: opts, base: base, runtimes: map[string]*Runtime{}}
}

// Register adds a service every runnable login runs. Register before the
// first Reload; a later registration reaches logins on their next start.
func (m *Manager) Register(name string, s Service) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.services = append(m.services, namedService{name: name, run: s})
}

// Reload reads the registry and reconciles the runtimes with it: new logins
// get a runtime, removed ones stop, and services run exactly for logins that
// have sync enabled, a working session, and their team's binding. Returns
// the registry revision.
func (m *Manager) Reload(ctx context.Context) (uint64, error) {
	m.reloadMu.Lock()
	defer m.reloadMu.Unlock()
	return m.reloadLocked(ctx)
}

func (m *Manager) reloadLocked(ctx context.Context) (uint64, error) {
	reg, err := m.opts.Auth.Load(ctx)
	blocked := map[string]error{}
	if err == nil {
		for i := range reg.Logins {
			if berr := m.bind(ctx, &reg.Logins[i]); berr != nil {
				blocked[reg.Logins[i].Name] = berr
			}
		}
	}
	m.mu.Lock()
	m.loadErr = err
	if err != nil {
		m.mu.Unlock()
		return 0, err
	}
	services := append([]namedService(nil), m.services...)
	var halting []<-chan struct{}
	seen := map[string]bool{}
	for i := range reg.Logins {
		l := &reg.Logins[i]
		seen[l.Name] = true
		rt := m.runtimes[l.Name]
		// Identity is fixed per runtime: another team or user is a new one.
		if rt == nil || rt.teamID != l.TeamID || rt.userID != l.UserID {
			if rt != nil {
				halting = append(halting, rt.halt())
			}
			rt = m.newRuntime(l)
			m.runtimes[l.Name] = rt
		}
		run, renewed := rt.apply(l, blocked[l.Name])
		if run {
			if renewed {
				halting = append(halting, rt.halt())
			}
			rt.start(m.base, services, m.serviceExit(rt))
		} else {
			halting = append(halting, rt.halt())
		}
		rt.startLocal(m.base, m.localServices, m.serviceExit(rt))
	}
	for name, rt := range m.runtimes {
		if !seen[name] {
			halting = append(halting, rt.halt())
			delete(m.runtimes, name)
		}
	}
	m.active, m.revision = reg.Active, reg.Revision
	m.mu.Unlock()

	for _, done := range halting {
		<-done
	}
	m.opts.Log.Info("login registry loaded", "revision", reg.Revision, "logins", len(reg.Logins))
	return reg.Revision, nil
}

func (m *Manager) newRuntime(l *auth.Login) *Runtime {
	rt := &Runtime{name: l.Name, workspace: l.Workspace, teamID: l.TeamID, userID: l.UserID}
	rt.client = m.opts.NewClient(slackapi.Options{
		Credentials:      rt,
		Logger:           m.opts.Log.With("login", l.Name),
		OnSessionInvalid: func(inv *slackapi.SessionInvalidError) { m.expire(rt, inv) },
	})
	return rt
}

// expire is the one place a Slack session rejection lands: the login turns
// expired in memory at once, its services stop, and the registry records it
// unless the session was replaced meanwhile.
func (m *Manager) expire(rt *Runtime, inv *slackapi.SessionInvalidError) {
	if !rt.expire(inv.Generation, inv.Code) {
		return
	}
	m.opts.Log.Warn("slack rejected the login's session; stopped its services",
		"login", rt.name, "generation", inv.Generation, "code", inv.Code)
	m.wg.Go(func() {
		if _, err := m.opts.Auth.MarkExpired(context.WithoutCancel(m.base), rt.name, inv.Generation, inv.Code); err != nil {
			m.opts.Log.Error("cannot record the expired login in the registry", "login", rt.name, "error", err)
		}
	})
}

func (m *Manager) serviceExit(rt *Runtime) func(string, error) {
	return func(name string, err error) {
		if err != nil && !errors.Is(err, context.Canceled) {
			m.opts.Log.Error("login service stopped", "login", rt.name, "service", name, "error", err)
		}
	}
}

// Login returns the runtime a request acts on: name, or the active login when
// name is empty. An unknown login is not_found; no active login, an expired
// session, a team bound to another user, or an unreadable registry is class auth.
func (m *Manager) Login(name string) (*Runtime, error) {
	rt, err := m.Reader(name)
	if err != nil {
		return nil, err
	}
	if err := rt.Expired(); err != nil {
		return nil, err
	}
	return rt, nil
}

// Reader is Login for archive reads: an expired session still reads what is
// stored.
func (m *Manager) Reader(name string) (*Runtime, error) {
	m.mu.Lock()
	if m.loadErr != nil {
		err := m.loadErr
		m.mu.Unlock()
		return nil, err
	}
	if name == "" {
		name = m.active
		if name == "" {
			have := len(m.runtimes) > 0
			m.mu.Unlock()
			return nil, auth.NoActiveLogin(have)
		}
	}
	rt := m.runtimes[name]
	m.mu.Unlock()
	if rt == nil {
		return nil, auth.UnknownLogin(name)
	}
	if err := rt.Blocked(); err != nil {
		return nil, err
	}
	return rt, nil
}

// Logins returns every login's runtime, ordered by name.
func (m *Manager) Logins() []*Runtime {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]*Runtime, 0, len(m.runtimes))
	for _, rt := range m.runtimes {
		out = append(out, rt)
	}
	slices.SortFunc(out, func(a, b *Runtime) int { return strings.Compare(a.name, b.name) })
	return out
}

// Revision is the registry revision last loaded.
func (m *Manager) Revision() uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.revision
}

// Close stops every login's services and waits for them and for pending
// registry writes. It waits for a running reload or purge first, so neither
// touches the store after Close.
func (m *Manager) Close() {
	m.reloadMu.Lock()
	defer m.reloadMu.Unlock()
	m.mu.Lock()
	var halting []<-chan struct{}
	for _, rt := range m.runtimes {
		halting = append(halting, rt.halt())
	}
	m.mu.Unlock()
	for _, done := range halting {
		<-done
	}
	m.wg.Wait()
}
