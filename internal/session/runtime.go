package session

import (
	"context"
	"sync"
	"time"

	"github.com/AndreiD108/slack-cli/internal/auth"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// Service is a per-login background job. It runs until ctx ends; the
// session starts and stops it, so it never manages its own lifecycle.
type Service func(ctx context.Context, rt *Runtime) error

// Runtime is one login inside the daemon: decrypted credentials in memory,
// its Slack client and pace clock, and its running services. It is the
// client's Credentials, so a re-login reaches the next request.
type Runtime struct {
	name      string
	workspace string
	teamID    string
	userID    string
	client    *slackapi.Client

	mu           sync.Mutex
	session      slackapi.Session
	consent      auth.ConsentVerifier
	sync         bool
	rescan       time.Duration
	days         int64     // registry history days
	floor        time.Time // registry history floor; zero without an anchor
	expired      string    // Slack's rejection code; "" while the session works
	blocked      error     // why the team's archive refuses this login; nil when bound
	running      bool
	stop         context.CancelFunc
	done         chan struct{}
	verifyMu     sync.Mutex // serializes consent checks for this login
	localRunning bool
	localStop    context.CancelFunc
	localDone    chan struct{}
}

// Name is the login name.
func (r *Runtime) Name() string { return r.name }

// Workspace is the workspace host.
func (r *Runtime) Workspace() string { return r.workspace }

// TeamID is the Slack team id.
func (r *Runtime) TeamID() string { return r.teamID }

// UserID is the logged-in user's id.
func (r *Runtime) UserID() string { return r.userID }

// Client is the login's Slack client. Every Slack call for this login goes
// through it so the pace clock and expiry handling cover all of them.
func (r *Runtime) Client() *slackapi.Client { return r.client }

// Session implements slackapi.Credentials.
func (r *Runtime) Session(context.Context) (slackapi.Session, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.session, nil
}

// Expired returns the auth failure when Slack has rejected this login.
func (r *Runtime) Expired() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.expired == "" {
		return nil
	}
	return auth.ExpiredError(r.name, r.workspace, r.expired)
}

// Blocked returns the failure when the store holds another user's archive
// for this login's team.
func (r *Runtime) Blocked() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.blocked
}

// Scope is the store write scope of the current session: writes fetched
// under a replaced session fail with store.ErrStaleGeneration.
func (r *Runtime) Scope() store.Scope {
	r.mu.Lock()
	defer r.mu.Unlock()
	return store.Scope{TeamID: r.teamID, Generation: r.session.Generation}
}

// SyncEnabled reports the registry's sync setting for this login.
func (r *Runtime) SyncEnabled() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.sync
}

// UnjoinedRescan is the registry's unjoined rescan period for this login.
func (r *Runtime) UnjoinedRescan() time.Duration {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.rescan
}

// HistoryFloor is the oldest time this login's history passes fetch, from
// the registry's history days and anchor.
func (r *Runtime) HistoryFloor() time.Time {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.floor
}

// HistoryDays is the registry's history days for this login.
func (r *Runtime) HistoryDays() int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.days
}

// apply copies a registry login and its binding outcome into the runtime.
// It reports whether its services should run, and whether the login holds a
// new session: running services then restart so they work under its
// generation.
func (r *Runtime) apply(l *auth.Login, blocked error) (run, renewed bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.blocked = blocked
	// An expiry seen in memory but not yet written stays until a new session.
	renewed = r.session.Generation != 0 && r.session.Generation != l.Generation
	if r.session.Generation != l.Generation {
		r.expired = ""
	}
	r.session = slackapi.Session{Workspace: l.Workspace, XOXC: l.XOXC, XOXD: l.XOXD, Generation: l.Generation}
	r.consent = l.Consent
	r.sync, r.rescan = l.SyncEnabled, l.UnjoinedRescan()
	r.days, r.floor = l.HistoryDays, l.HistoryFloor()
	if l.Expired != nil && l.Expired.Generation == l.Generation {
		r.expired = l.Expired.Reason
		if r.expired == "" {
			r.expired = "invalid_auth"
		}
	}
	return r.sync && r.expired == "" && r.blocked == nil, renewed
}

// start runs every service under a context derived from base, once the
// previous run's services have exited. No-op when already running, disabled,
// or expired: checking under the lock keeps a concurrent expiry from being
// undone.
func (r *Runtime) start(base context.Context, services []namedService, onExit func(string, error)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.running || !r.sync || r.expired != "" || r.blocked != nil {
		return
	}
	ctx, cancel := context.WithCancel(base)
	prev, done := r.done, make(chan struct{})
	r.running, r.stop, r.done = true, cancel, done
	go func() {
		defer close(done)
		if prev != nil {
			<-prev
		}
		var wg sync.WaitGroup
		for _, s := range services {
			wg.Go(func() { onExit(s.name, s.run(ctx, r)) })
		}
		wg.Wait()
	}()
}

// halt cancels the services and returns a channel closed once the last
// run's services have exited. It never waits itself, so a service may
// trigger it from its own goroutine.
func (r *Runtime) halt() <-chan struct{} {
	r.mu.Lock()
	defer r.mu.Unlock()
	remote := r.haltLocked()
	if r.localRunning {
		r.localRunning = false
		r.localStop()
	}
	local := r.localDone
	done := make(chan struct{})
	go func() {
		<-remote
		if local != nil {
			<-local
		}
		close(done)
	}()
	return done
}

func (r *Runtime) haltLocked() <-chan struct{} {
	if r.running {
		r.running = false
		r.stop()
	}
	if r.done == nil {
		closed := make(chan struct{})
		close(closed)
		return closed
	}
	return r.done
}

// Running reports whether the login's services run.
func (r *Runtime) Running() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.running
}

// expire records a rejection of generation and stops the services in the
// same step, so a re-login applied meanwhile is never stopped by it. It
// reports whether it applied: a rejection of a replaced session is ignored.
func (r *Runtime) expire(generation uint64, code string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.session.Generation != generation || r.expired != "" {
		return false
	}
	r.expired = code
	r.haltLocked()
	return true
}
