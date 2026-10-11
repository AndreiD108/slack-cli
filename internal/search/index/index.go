// Package index keeps the search chunks current: it is the one consumer of
// the store's pending_changes queue, re-chunks only the threads and
// timeline stretches a change touches, keeps one full-text table per tier,
// and queues re-embedding work for the vector addon.
package index

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/AndreiD108/slack-cli/internal/foreground"
	"github.com/AndreiD108/slack-cli/internal/search/chunker"
	"github.com/AndreiD108/slack-cli/internal/store"
)

const (
	drainBatch = 1000
	retryAfter = 30 * time.Second
)

// Indexer drains pending changes into the chunk tables.
type Indexer struct {
	store        *store.Store
	log          *slog.Logger
	now          func() time.Time
	beforeCommit func() error // tests: fail a pass after its writes
}

// New returns an indexer over s.
func New(s *store.Store, log *slog.Logger) *Indexer {
	return &Indexer{store: s, log: log, now: time.Now}
}

// Run rebuilds workspaces chunked by another chunker version, then drains
// on every store signal until ctx ends. A failed step is logged and
// retried; changes stay queued until a drain commits them.
func (ix *Indexer) Run(ctx context.Context) {
	checked := false
	for {
		if err := foreground.Wait(ctx); err != nil {
			return
		}
		var err error
		if !checked {
			err = ix.CheckVersions(ctx)
			checked = err == nil
		}
		if err == nil {
			err = ix.Drain(ctx)
		}
		var retry <-chan time.Time
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			ix.log.Error("search index update failed; retrying", "error", err, "retry_in", retryAfter)
			retry = time.After(retryAfter)
		}
		select {
		case <-ctx.Done():
			return
		case <-ix.store.Changed():
		case <-retry:
		}
	}
}

// Drain applies every queued change, a batch at a time, until the queue is
// empty.
func (ix *Indexer) Drain(ctx context.Context) error {
	for {
		if err := foreground.Wait(ctx); err != nil {
			return err
		}
		changes, err := ix.store.PendingChanges(ctx, drainBatch)
		if err != nil {
			return err
		}
		if len(changes) == 0 {
			return nil
		}
		// Names load after the batch is read, so they include every user
		// change in it; later ones queue their own rows.
		cache := names{}
		for _, w := range plan(store.Collapse(changes)) {
			works := []work{w}
			if w.users != nil {
				if works, err = ix.userWork(ctx, w); err != nil {
					return err
				}
			}
			for _, w := range works {
				if err := ix.apply(ctx, cache, w); err != nil && !errors.Is(err, store.ErrChangesGone) {
					return err
				}
			}
		}
	}
}

// work is one transaction's worth: a container pass, every pass of a
// conversation that is being rebuilt, or a team's user changes (conv "").
type work struct {
	team, conv string
	threadTS   string
	rebuild    bool
	tier       bool
	ts         []string
	users      []string
	ids        []int64 // acked by this pass
	fence      []int64 // must still be queued; acked by a later pass
}

// plan folds a conversation's passes into its rebuild when one is queued.
func plan(passes []store.Pass) []work {
	type key struct{ team, conv string }
	rebuilds := map[key]int{}
	var out []work
	for _, p := range passes {
		if slices.Contains(p.Ops, store.OpRebuild) {
			rebuilds[key{p.TeamID, p.ConversationID}] = -1
		}
	}
	for _, p := range passes {
		k := key{p.TeamID, p.ConversationID}
		if i, ok := rebuilds[k]; ok {
			if i < 0 {
				rebuilds[k] = len(out)
				out = append(out, work{team: p.TeamID, conv: p.ConversationID, rebuild: true})
				i = len(out) - 1
			}
			out[i].ids = append(out[i].ids, p.IDs...)
			continue
		}
		out = append(out, work{
			team: p.TeamID, conv: p.ConversationID, threadTS: p.ThreadTS,
			tier: slices.Contains(p.Ops, store.OpTier), ts: p.TS, users: p.Users, ids: p.IDs,
		})
	}
	return out
}

// apply reads and chunks outside the writer, then writes and acks in one
// transaction. A change committed meanwhile has its own queued row, so the
// next drain corrects anything read before it.
func (ix *Indexer) apply(ctx context.Context, cache names, w work) error {
	if err := foreground.Wait(ctx); err != nil {
		return err
	}
	l := &loader{db: ix.store.Reader(), team: w.team, conv: w.conv, names: cache}
	write, err := ix.build(ctx, l, w)
	if err != nil {
		return err
	}
	if err := foreground.Wait(ctx); err != nil {
		return err
	}
	return ix.store.Write(ctx, func(tx *store.Tx) error {
		if err := tx.RequireChanges(w.fence); err != nil {
			return err
		}
		if err := tx.AckChanges(w.ids); err != nil || w.conv == "" {
			return err
		}
		wr := &writer{tx: tx, team: w.team, conv: w.conv, now: ix.now(), quiet: w.rebuild}
		if err := wr.noteVersion(); err != nil {
			return err
		}
		moved, err := wr.classify()
		if err != nil {
			return err
		}
		c, ok, err := wr.conversation()
		if err != nil {
			return err
		}
		if !ok {
			return wr.replace(c, "1", nil, nil)
		}
		if err := write(wr, c); err != nil {
			return err
		}
		if w.tier || moved {
			if err := wr.moveTier(c); err != nil {
				return err
			}
		}
		if ix.beforeCommit != nil {
			return ix.beforeCommit()
		}
		return nil
	})
}

type writeFunc func(*writer, conversation) error

// build computes the pass's chunks and returns the write that stores them.
func (ix *Indexer) build(ctx context.Context, l *loader, w work) (writeFunc, error) {
	if w.conv == "" {
		return nil, nil
	}
	if w.rebuild {
		return ix.buildAll(ctx, l)
	}
	threads, positions, err := affected(ctx, l, w)
	if err != nil {
		return nil, err
	}
	type threadSet struct {
		key  string
		rows []built
	}
	var sets []threadSet
	for _, key := range threads {
		rows, err := buildThread(ctx, l, key)
		if err != nil {
			return nil, err
		}
		sets = append(sets, threadSet{key, rows})
	}
	windows, err := l.windows(ctx, positions)
	if err != nil {
		return nil, err
	}
	return func(wr *writer, c conversation) error {
		for _, s := range sets {
			if err := wr.replace(c, "container = 'thread' AND container_key = ?", []any{s.key}, s.rows); err != nil {
				return err
			}
		}
		for _, win := range windows {
			if err := wr.replace(c, "container = 'timeline' AND container_key BETWEEN ? AND ?",
				[]any{win.lo, win.hi}, win.chunks()); err != nil {
				return err
			}
		}
		return nil
	}, nil
}

func (ix *Indexer) buildAll(ctx context.Context, l *loader) (writeFunc, error) {
	keys, err := l.threadKeys(ctx)
	if err != nil {
		return nil, fmt.Errorf("list threads of %s: %w", l.conv, err)
	}
	var rows []built
	for _, key := range keys {
		r, err := buildThread(ctx, l, key)
		if err != nil {
			return nil, err
		}
		rows = append(rows, r...)
	}
	timeline, err := l.timelineAll(ctx)
	if err != nil {
		return nil, err
	}
	if err := foreground.Wait(ctx); err != nil {
		return nil, err
	}
	rows = append(rows, window{msgs: timeline, to: len(timeline)}.chunks()...)
	return func(wr *writer, c conversation) error {
		return wr.replace(c, "1", nil, rows)
	}, nil
}

func buildThread(ctx context.Context, l *loader, key string) ([]built, error) {
	msgs, err := l.thread(ctx, key)
	if err != nil {
		return nil, err
	}
	var rows []built
	if err := foreground.Wait(ctx); err != nil {
		return nil, err
	}
	for _, c := range chunker.Thread(messagesOf(msgs)) {
		rows = append(rows, newBuilt(containerThread, key, key, c, msgs))
	}
	return rows, nil
}

// affected finds the thread containers and timeline positions a pass
// touches: the pass's thread, each message's current container, every
// thread holding a chunk built from one of its messages, and the timeline
// at each parent. Timeline positions never come from stored chunks: another
// pass of the same drain may already have rewritten them.
func affected(ctx context.Context, l *loader, w work) ([]string, []string, error) {
	threads := map[string]bool{}
	positions := map[string]bool{}
	if w.threadTS != "" {
		threads[w.threadTS] = true
	}
	for _, ts := range w.ts {
		var threadTS sql.NullString
		err := l.db.QueryRowContext(ctx, `SELECT thread_ts FROM messages WHERE team_id = ? AND conversation_id = ?
			AND ts = ?`, l.team, l.conv, ts).Scan(&threadTS)
		switch {
		case errors.Is(err, sql.ErrNoRows):
		case err != nil:
			return nil, nil, fmt.Errorf("read message %s/%s: %w", l.conv, ts, err)
		case threadTS.Valid:
			threads[threadTS.String] = true
			if threadTS.String == ts {
				positions[ts] = true // a parent may have just left the timeline
			}
		default:
			positions[ts] = true
		}
		rows, err := l.db.QueryContext(ctx, `SELECT DISTINCT c.container_key FROM chunk_messages m
			JOIN chunks c ON c.id = m.chunk_id
			WHERE m.team_id = ? AND m.conversation_id = ? AND m.ts = ? AND c.container = 'thread'`, l.team, l.conv, ts)
		if err != nil {
			return nil, nil, fmt.Errorf("read chunks of %s/%s: %w", l.conv, ts, err)
		}
		for rows.Next() {
			var key string
			if err := rows.Scan(&key); err != nil {
				_ = rows.Close()
				return nil, nil, fmt.Errorf("read chunks of %s/%s: %w", l.conv, ts, err)
			}
			threads[key] = true
		}
		if err := rows.Close(); err != nil {
			return nil, nil, fmt.Errorf("read chunks of %s/%s: %w", l.conv, ts, err)
		}
	}
	return sortedKeys(threads), sortedKeys(positions), nil
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}
