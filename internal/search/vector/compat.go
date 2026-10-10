package vector

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"

	"github.com/AndreiD108/slack-cli/internal/search/embed"
)

// sentinelTexts are embedded in both modes and compared with the stored
// vectors: the embed API names no model, so this is how a different
// embedder is noticed.
var sentinelTexts = []string{
	"Can someone review the deploy checklist before Friday's release?",
	"The quarterly budget spreadsheet is in the shared finance folder.",
	"Lunch is moved to the rooftop because the kitchen is being repainted.",
}

// SentinelThreshold is the cosine similarity every sentinel must reach
// against its stored vector for the embedder to count as the same one.
// Provisional. The smoke lane measured the configured embedder at 1.000000
// for a repeat and 0.999818 for a sentinel inside a batch of other texts
// (2026-10-09, same host); the margin covers precision and hardware drift.
const SentinelThreshold = 0.99

const (
	modeQuery = "query"
	modeChunk = "chunk"
)

// embedSentinels embeds the sentinels in query and chunk mode. epoch is the
// embedder epoch both calls ran under; ok is false when it moved between
// them, so the vectors may come from two embedders.
func (a *Addon) embedSentinels(ctx context.Context) (out []sentinel, epoch uint64, ok bool, err error) {
	qctx, cancel := context.WithTimeout(ctx, embed.QueryTimeout)
	defer cancel()
	queries, err := a.embed.Embed(qctx, sentinelTexts, embed.QueryInstruction)
	if err != nil {
		return nil, 0, false, err
	}
	first, _ := a.embed.State()
	chunks, err := a.embed.Chunks(ctx, sentinelTexts)
	if err != nil {
		return nil, 0, false, err
	}
	if len(queries[0]) != len(chunks[0]) {
		return nil, 0, false, fmt.Errorf("%w: query and chunk vectors have different sizes", embed.ErrDimension)
	}
	epoch, _ = a.embed.State()
	for i := range sentinelTexts {
		out = append(out, sentinel{ID: i, Mode: modeQuery, Vector: queries[i]}, sentinel{ID: i, Mode: modeChunk, Vector: chunks[i]})
	}
	return out, epoch, first == epoch, nil
}

// validate runs the gate when it is not validated for the embedder's
// current epoch:
//   - no generation stored: the sentinels become generation 1, and a reset
//     of every team fills a database that may have lost its rows;
//   - every sentinel at or above SentinelThreshold: validated as is;
//   - any below: the generation advances with the new sentinels, validated
//     at once, and a reset of every team re-embeds the index under it.
//
// An invalid or unavailable reply leaves the gate pending without changing the index.
func (a *Addon) validate(ctx context.Context, idx index) error {
	epoch, ready := a.embed.State()
	a.mu.Lock()
	current := a.validated && a.epoch == epoch && ready
	a.mu.Unlock()
	if current {
		return nil
	}
	vecs, epoch, ok, err := a.embedSentinels(ctx)
	if err != nil {
		return fmt.Errorf("embed sentinels: %w", err)
	}
	if !ok {
		return errors.New("embedder restarted while its sentinels were embedded; checking again")
	}
	if err := idx.EnsureDimensions(ctx, len(vecs[0].Vector)); err != nil {
		return err
	}
	gen, changed, err := idx.Generation(ctx)
	if err != nil {
		return err
	}
	same := false
	if gen > 0 {
		old, err := idx.Sentinels(ctx, gen)
		if err != nil {
			return err
		}
		same = matches(old, vecs)
	}
	if !same {
		// Queue the reset before the generation moves: a crash in between
		// leaves a harmless extra reset, never a generation with no rows.
		if err := a.src.enqueueResetAll(ctx); err != nil {
			return err
		}
		changed = gen > 0
		if changed {
			a.log.Warn("the embedder changed; rebuilding the vector index", "generation", gen+1)
		}
		gen++
		if err := idx.Advance(ctx, gen, vecs, changed); err != nil {
			return err
		}
	}
	canary := map[string][]float32{}
	for _, s := range vecs {
		if s.ID == 0 {
			canary[s.Mode] = s.Vector
		}
	}
	a.mu.Lock()
	a.gen, a.epoch, a.validated, a.changed, a.canary = gen, epoch, true, changed, canary
	a.mu.Unlock()
	return nil
}

// errCanary means the sentinel sent along with an embed request no longer
// matches the validated one: the embedder changed without an outage any
// call saw. The gate goes back to pending.
var errCanary = errors.New("the embedder answered the sentinel differently; checking it again")

// embedChecked embeds texts in mode for use with generation gen, with the
// first sentinel appended. It fails with errCanary when the sentinel's
// vector moved (the epoch alone misses an embedder swapped between two
// calls) or when gen is no longer the validated generation before or after
// the request, so a vector is never paired with another model's rows.
func (a *Addon) embedChecked(ctx context.Context, texts []string, mode string, gen int) ([][]float32, error) {
	a.mu.Lock()
	ref, current := a.canary[mode], a.validated && a.gen == gen
	a.mu.Unlock()
	if !current {
		return nil, errCanary
	}
	in := append(slices.Clone(texts), sentinelTexts[0])
	var vecs [][]float32
	var err error
	if mode == modeQuery {
		qctx, cancel := context.WithTimeout(ctx, embed.QueryTimeout)
		defer cancel()
		vecs, err = a.embed.Embed(qctx, in, embed.QueryInstruction)
	} else {
		vecs, err = a.embed.Chunks(ctx, in)
	}
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.validated || a.gen != gen {
		return nil, errCanary
	}
	if cosine(ref, vecs[len(texts)]) < SentinelThreshold {
		a.validated = false
		return nil, errCanary
	}
	return vecs[:len(texts)], nil
}

// matches reports whether every stored sentinel has a fresh counterpart at
// or above the threshold.
func matches(stored, fresh []sentinel) bool {
	if len(stored) != len(fresh) {
		return false
	}
	byKey := map[[2]any][]float32{}
	for _, s := range fresh {
		byKey[[2]any{s.ID, s.Mode}] = s.Vector
	}
	for _, s := range stored {
		v, ok := byKey[[2]any{s.ID, s.Mode}]
		if !ok || cosine(s.Vector, v) < SentinelThreshold {
			return false
		}
	}
	return true
}

func cosine(a, b []float32) float64 {
	if len(a) != len(b) || len(a) == 0 {
		return 0
	}
	var dot, na, nb float64
	for i := range a {
		dot += float64(a[i]) * float64(b[i])
		na += float64(a[i]) * float64(a[i])
		nb += float64(b[i]) * float64(b[i])
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / math.Sqrt(na*nb)
}

// Cosine is the cosine similarity of two vectors; the smoke lane measures
// the embedder's repeat similarity with it.
func Cosine(a, b []float32) float64 { return cosine(a, b) }

// Sentinels returns the sentinel texts, for the smoke lane.
func Sentinels() []string { return append([]string(nil), sentinelTexts...) }
