package vector

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/AndreiD108/slack-cli/internal/foreground"
)

// Worker pacing.
const (
	backlogBatch = 256 // backlog rows, and chunk ids per reset page
	embedBatch   = 32  // texts per embed request, sent one after another
	pollEvery    = time.Second
	probeEvery   = 5 * time.Second
	minBackoff   = time.Second
	maxBackoff   = 30 * time.Second
)

// Run connects, validates the embedder, and drains the embed backlog
// until ctx ends. It never blocks the daemon: failures are reported by
// Health and retried on a backoff; an idle worker probes the embedder so
// an outage or restart moves the gate back to pending.
func (a *Addon) Run(ctx context.Context) {
	if a == nil || a.cfg.Problem != "" {
		return
	}
	defer func() {
		if idx := a.index(); idx != nil {
			idx.Close()
		}
	}()
	backoff := minBackoff
	var lastErr string
	lastProbe := time.Now()
	for {
		idle, err := a.step(ctx)
		if ctx.Err() != nil {
			return
		}
		wait := time.Duration(0)
		switch {
		case err != nil:
			if msg := err.Error(); msg != lastErr {
				a.log.Warn("vector index worker", "error", msg, "retry_in", backoff)
				lastErr = msg
			}
			wait, backoff = backoff, min(backoff*2, maxBackoff)
		case idle:
			lastErr, backoff, wait = "", minBackoff, pollEvery
			if time.Since(lastProbe) >= probeEvery {
				lastProbe = time.Now()
				if err := foreground.Wait(ctx); err != nil {
					return
				}
				_ = a.embed.Ready(ctx)
			}
		default:
			lastErr, backoff = "", minBackoff
		}
		if wait > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
		}
	}
}

// step does one unit of work: connect, validate, or drain one batch.
func (a *Addon) step(ctx context.Context) (idle bool, err error) {
	if err := foreground.Wait(ctx); err != nil {
		return false, err
	}
	defer func() { a.noteDB(err) }()
	idx, err := a.connect(ctx)
	if err != nil {
		return false, err
	}
	if err := a.validate(ctx, idx); err != nil {
		return false, err
	}
	if a.faulted() {
		if _, _, err := idx.Generation(ctx); err != nil {
			return false, err
		}
	}
	return a.drain(ctx, idx)
}

// connect opens the index once; a failure is kept as the reason search
// and health report.
func (a *Addon) connect(ctx context.Context) (index, error) {
	if idx := a.index(); idx != nil {
		return idx, nil
	}
	archive, err := a.src.archive(ctx)
	if err != nil {
		return nil, err
	}
	idx, err := a.open(ctx, archive)
	if err != nil {
		var u *Unavailable
		if errors.As(err, &u) {
			a.setConn(u)
		}
		return nil, err
	}
	a.mu.Lock()
	a.idx, a.conn = idx, nil
	a.mu.Unlock()
	return idx, nil
}

// drain processes the oldest backlog rows: a reset alone, or the add and
// remove rows before the next reset.
func (a *Addon) drain(ctx context.Context, idx index) (idle bool, err error) {
	rows, err := a.src.backlog(ctx, backlogBatch)
	if err != nil {
		return false, err
	}
	if len(rows) == 0 {
		// A crash between a reset's ack and the flag's clear leaves the
		// flag set with nothing queued; clear it here.
		return true, a.finishChange(ctx, idx)
	}
	if rows[0].Op == "reset" {
		return a.reset(ctx, idx, rows[0])
	}
	var acks, ids []int64
	for _, r := range rows {
		if r.Op == "reset" {
			break
		}
		acks = append(acks, r.ID)
		if !slices.Contains(ids, r.ChunkID) {
			ids = append(ids, r.ChunkID)
		}
	}
	if err := a.sync(ctx, idx, ids); err != nil {
		return false, err
	}
	return false, a.src.ack(ctx, acks)
}

// reset makes the vectors of the row's scope equal the current chunks:
// every chunk is synced (re-embedded when its hash or generation differs),
// then rows without a chunk are deleted. It waits while the index still
// has rebuild passes queued in the scope, since those queue no rows of
// their own. Re-running it after a crash is safe.
func (a *Addon) reset(ctx context.Context, idx index, row backlogRow) (idle bool, err error) {
	busy, err := a.src.rebuilding(ctx, row.Team)
	if err != nil || busy {
		return busy, err
	}
	for after := int64(0); ; {
		if err := foreground.Wait(ctx); err != nil {
			return false, err
		}
		ids, err := a.src.chunkPage(ctx, row.Team, after, backlogBatch)
		if err != nil {
			return false, err
		}
		if len(ids) == 0 {
			break
		}
		if err := a.sync(ctx, idx, ids); err != nil {
			return false, err
		}
		after = ids[len(ids)-1]
	}
	for after := int64(0); ; {
		if err := foreground.Wait(ctx); err != nil {
			return false, err
		}
		ids, err := idx.Page(ctx, row.Team, after, backlogBatch)
		if err != nil {
			return false, err
		}
		if len(ids) == 0 {
			break
		}
		live, err := a.src.existing(ctx, ids)
		if err != nil {
			return false, err
		}
		gone := slices.DeleteFunc(slices.Clone(ids), func(id int64) bool { return live[id] })
		if len(gone) > 0 {
			gen, _, ok := a.gate()
			if !ok {
				return false, errors.New("embedder gate moved during a reset; resuming once it validates")
			}
			if err := idx.Apply(ctx, gen, nil, gone); err != nil {
				return false, err
			}
		}
		after = ids[len(ids)-1]
	}
	if err := a.src.ack(ctx, []int64{row.ID}); err != nil {
		return false, err
	}
	if row.Team == "" {
		return false, a.finishChange(ctx, idx)
	}
	return false, nil
}

// finishChange clears embedder_changed once no reset of every team is left.
func (a *Addon) finishChange(ctx context.Context, idx index) error {
	a.mu.Lock()
	changed := a.changed
	a.mu.Unlock()
	if !changed {
		return nil
	}
	queued, err := a.src.resetsAll(ctx)
	if err != nil || queued {
		return err
	}
	if err := idx.ClearChanged(ctx); err != nil {
		return err
	}
	a.mu.Lock()
	a.changed = false
	a.mu.Unlock()
	a.log.Info("vector index rebuilt for the new embedder")
	return nil
}

// sync makes the vector rows of ids match their chunks now: a missing
// chunk's row is deleted; a row with the chunk's hash and the current
// generation keeps its vector (its metadata is refreshed); otherwise a
// vector with the same hash in the generation is copied, or the text is
// embedded. Writes carry the generation the batch started under and are
// discarded when it moved.
func (a *Addon) sync(ctx context.Context, idx index, ids []int64) error {
	if err := foreground.Wait(ctx); err != nil {
		return err
	}
	gen, epoch, ok := a.gate()
	if !ok {
		return errors.New("embedder gate is not validated; batch left in the backlog")
	}
	chunks, err := a.src.chunks(ctx, ids)
	if err != nil {
		return err
	}
	have, err := idx.Stored(ctx, ids)
	if err != nil {
		return err
	}
	var deletes []int64
	var puts []put
	need := map[string][]chunkRow{}
	for _, id := range ids {
		c, ok := chunks[id]
		s, stored := have[id]
		switch {
		case !ok:
			if stored {
				deletes = append(deletes, id)
			}
		case stored && s.Hash == c.Hash && s.Gen == gen:
			if !s.Meta.equal(c.Meta) {
				puts = append(puts, put{ChunkID: id, Hash: c.Hash, Meta: c.Meta, From: id})
			}
		default:
			need[c.Hash] = append(need[c.Hash], c)
		}
	}
	hashes := make([]string, 0, len(need))
	for h := range need {
		hashes = append(hashes, h)
	}
	slices.Sort(hashes)
	reuse, err := idx.Reusable(ctx, gen, hashes)
	if err != nil {
		return err
	}
	var texts []string
	var owners [][]chunkRow
	for _, h := range hashes {
		if from, ok := reuse[h]; ok {
			for _, c := range need[h] {
				puts = append(puts, put{ChunkID: c.ID, Hash: h, Meta: c.Meta, From: from})
			}
			continue
		}
		texts = append(texts, need[h][0].Text)
		owners = append(owners, need[h])
	}
	for start := 0; start < len(texts); start += embedBatch {
		if err := foreground.Wait(ctx); err != nil {
			return err
		}
		end := min(start+embedBatch, len(texts))
		vecs, err := a.embedChecked(ctx, texts[start:end], modeChunk, gen)
		if err != nil {
			return err
		}
		for i, v := range vecs {
			for _, c := range owners[start+i] {
				puts = append(puts, put{ChunkID: c.ID, Hash: c.Hash, Meta: c.Meta, Vector: v})
			}
		}
	}
	if err := foreground.Wait(ctx); err != nil {
		return err
	}
	if now, nowEpoch, ok := a.gate(); !ok || now != gen || nowEpoch != epoch {
		return errors.New("embedder gate moved while a batch was embedded; batch discarded")
	}
	if len(puts) == 0 && len(deletes) == 0 {
		return nil
	}
	if err := idx.Apply(ctx, gen, puts, deletes); err != nil {
		var moved errGenerationMoved
		if errors.As(err, &moved) {
			a.mu.Lock()
			a.validated = false
			a.mu.Unlock()
		}
		return err
	}
	return nil
}
