package daemon

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/AndreiD108/slack-cli/internal/daemon/httpapi"
	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/foreground"
	"github.com/AndreiD108/slack-cli/internal/inbox"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/session"
	"github.com/AndreiD108/slack-cli/internal/store"
	slacksync "github.com/AndreiD108/slack-cli/internal/sync"
)

// purgeReplyWait bounds how long the purge route waits before answering
// "running": under the client's request timeout.
const purgeReplyWait = 20 * time.Second

// worker is a background loop that can be stopped and started again.
type worker struct {
	base context.Context
	run  func(context.Context)

	mu     sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}
}

func (w *worker) start() {
	w.mu.Lock()
	defer w.mu.Unlock()
	ctx, cancel := context.WithCancel(w.base)
	done := make(chan struct{})
	w.cancel, w.done = cancel, done
	go func() {
		defer close(done)
		w.run(ctx)
	}()
}

func (w *worker) stop() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.cancel()
	<-w.done
}

// purger runs archive purges in the daemon's maintenance window, one at a
// time, and keeps each result until sync status shows it.
type purger struct {
	db       *store.Store
	sessions *session.Manager
	window   *httpapi.Window
	priority *foreground.Gate
	index    *worker
	log      *slog.Logger
	wait     time.Duration

	jobs    sync.WaitGroup
	mu      sync.Mutex
	running string                    // login of the purge in progress
	results map[string]wire.SyncPurge // finished purges no reply carried
}

// purgeJob is one purge; waiting is true while its request still waits.
type purgeJob struct {
	done     chan struct{}
	waiting  bool
	finished bool
	result   wire.SyncPurge
	err      error
}

// Purge closes the window and purges rt's team in the background; it
// answers with the result, or state running when the purge outlives wait.
func (p *purger) Purge(ctx context.Context, rt *session.Runtime, scope store.Scope) (wire.SyncPurge, error) {
	if !p.window.Close() {
		return wire.SyncPurge{}, httpapi.Purging()
	}
	job := &purgeJob{done: make(chan struct{}), waiting: true}
	p.mu.Lock()
	p.running = rt.Name()
	delete(p.results, rt.Name())
	p.mu.Unlock()
	p.jobs.Go(func() { p.run(rt, scope, job) })
	timer := time.NewTimer(p.wait)
	defer timer.Stop()
	select {
	case <-job.done:
		return job.result, job.err
	case <-timer.C:
	case <-ctx.Done():
	}
	p.mu.Lock()
	finished := job.finished
	if !finished {
		job.waiting = false
	}
	p.mu.Unlock()
	if finished {
		<-job.done
		return job.result, job.err
	}
	return wire.SyncPurge{State: wire.PurgeRunning, NextStep: purgeRunningStep}, nil
}

const purgeRunningStep = "run `slack-cli sync status`: the login shows state purging until the purge ends, then its purge result once"

// Wait waits for a purge in progress; the daemon calls it before closing
// the store.
func (p *purger) Wait() { p.jobs.Wait() }

func (p *purger) run(rt *session.Runtime, scope store.Scope, job *purgeJob) {
	ctx := context.Background()
	job.result, job.err = p.purge(ctx, rt, scope)
	p.mu.Lock()
	job.finished = true
	if !job.waiting {
		r := job.result
		if job.err != nil {
			f := failure.From(job.err)
			r.Error = &wire.ErrorBody{Class: f.Class, Message: f.Message, NextStep: f.NextStep, Details: f.Details}
		}
		p.results[rt.Name()] = r
	}
	p.running = ""
	p.mu.Unlock()
	p.window.Open()
	close(job.done)
}

// purge drains the window, stops every login's services and the index
// worker, deletes in one team transaction, compacts, and starts it all
// again; run reopens the window.
func (p *purger) purge(ctx context.Context, rt *session.Runtime, scope store.Scope) (wire.SyncPurge, error) {
	p.window.Drain()
	release := p.priority.Begin(ctx)
	defer release()
	out := wire.SyncPurge{State: wire.PurgeDone}
	before, err := p.db.Size()
	if err != nil {
		return out, err
	}
	p.log.Info("archive purge started", "login", rt.Name(), "team", rt.TeamID())
	err = p.sessions.Maintain(ctx, func(ctx context.Context) error {
		p.index.stop()
		defer p.index.start()
		var purged store.AgePurged
		err := p.db.WriteTeam(ctx, scope, func(tx *store.TeamTx) error {
			var err error
			if purged, err = tx.PurgeOlder(slacksync.PurgeCutoffs(rt.History())); err != nil {
				return err
			}
			if err := slacksync.ClampCursors(tx, purged.Cutoffs); err != nil {
				return err
			}
			_, err = inbox.InvalidatePurged(tx)
			return err
		})
		if err != nil {
			return failure.Wrap(failure.Internal, "the archive purge failed; nothing was deleted",
				"check the daemon log, then rerun the same `slack-cli sync enable --purge`", err)
		}
		out.MessagesDeleted, out.ThreadsKept = purged.Messages, purged.ThreadsKept
		if err := p.db.Compact(ctx); err != nil {
			f := failure.From(err)
			return failure.Wrap(failure.Internal,
				fmt.Sprintf("deleted %d messages, but compacting the archive failed: %s", out.MessagesDeleted, f.Message),
				"fix that, then rerun the same `slack-cli sync enable --purge`: it deletes nothing more and compacts", err).
				WithDetails(map[string]any{"messages_deleted": out.MessagesDeleted, "threads_kept": out.ThreadsKept})
		}
		return nil
	})
	if after, serr := p.db.Size(); serr == nil && after < before {
		out.BytesReclaimed = before - after
	}
	if err != nil {
		p.log.Error("archive purge failed", "login", rt.Name(), "error", err)
		return out, err
	}
	p.log.Info("archive purge done", "login", rt.Name(), "messages_deleted", out.MessagesDeleted,
		"threads_kept", out.ThreadsKept, "bytes_reclaimed", out.BytesReclaimed)
	return out, nil
}

// Status marks every login purging while the window is closed, attaches the
// running purge, and hands a finished result to the first reply showing it.
func (p *purger) Status(s *wire.SyncStatus) {
	closed := p.window.Closed()
	p.mu.Lock()
	defer p.mu.Unlock()
	for i := range s.Logins {
		l := &s.Logins[i]
		if closed {
			l.State, l.NextStep = wire.SyncPurging, "retry in 30 seconds"
		}
		if l.Login == p.running {
			l.Purge = &wire.SyncPurge{State: wire.PurgeRunning}
			continue
		}
		if r, ok := p.results[l.Login]; ok {
			l.Purge = &r
			delete(p.results, l.Login)
		}
	}
}
