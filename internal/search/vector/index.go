package vector

import (
	"context"
	"fmt"
	"slices"
)

// Meta is the filter metadata a vector row copies from its chunk row.
type Meta struct {
	Team         string
	Conversation string
	Kind         string
	Tier         string
	Authors      []string
	TSMin, TSMax string
}

func (m Meta) equal(o Meta) bool {
	return m.Team == o.Team && m.Conversation == o.Conversation && m.Kind == o.Kind && m.Tier == o.Tier &&
		slices.Equal(m.Authors, o.Authors) && m.TSMin == o.TSMin && m.TSMax == o.TSMax
}

// stored is a vector row's state.
type stored struct {
	Hash string
	Gen  int
	Meta Meta
}

// put writes one vector row: either Vector, or a copy of the embedding the
// row of chunk From holds (From may be the chunk itself: metadata only).
type put struct {
	ChunkID int64
	Hash    string
	Meta    Meta
	Vector  []float32
	From    int64
}

// sentinel is one stored sentinel vector.
type sentinel struct {
	ID     int
	Mode   string // query | chunk
	Vector []float32
}

// Query is a dense retrieval: the same filters as the lexical leg, over
// the searched tiers.
type Query struct {
	TeamID        string
	Text          string
	Tiers         []string
	Conversations []string
	Kinds         []string
	Authors       []string
	Since, Until  string
	Limit         int
}

// Hit is one dense candidate, nearest first. Hash is the content hash the
// vector was embedded from; search drops the hit when the chunk changed.
// Distance is the cosine distance to the query, 0 to 2.
type Hit struct {
	ChunkID  int64
	Hash     string
	Tier     string
	Distance float64
}

// errGenerationMoved means a write was refused because the generation it
// was embedded under is no longer current.
type errGenerationMoved struct{}

func (errGenerationMoved) Error() string { return "embedding generation moved; batch discarded" }

// dbError marks a failure of the vector database, as opposed to the
// embedder or the store; health reports it until a later call succeeds.
type dbError struct{ err error }

func (e dbError) Error() string { return e.err.Error() }
func (e dbError) Unwrap() error { return e.err }

func dbFail(op string, err error) error { return dbError{fmt.Errorf("%s: %w", op, err)} }

// index is one archive's vector store. Every method is scoped to the
// archive it was opened for.
type index interface {
	// EnsureDimensions prepares nearest-neighbor queries for this vector size.
	EnsureDimensions(ctx context.Context, dimensions int) error
	// Generation returns the current generation (0 when none is stored)
	// and whether an embedder change is still being rebuilt.
	Generation(ctx context.Context) (gen int, changed bool, err error)
	Sentinels(ctx context.Context, gen int) ([]sentinel, error)
	// Advance stores gen's sentinels and makes gen current, setting the
	// changed flag; the archive's vectors and old sentinels are deleted atomically.
	Advance(ctx context.Context, gen int, s []sentinel, changed bool) error
	ClearChanged(ctx context.Context) error
	Stored(ctx context.Context, ids []int64) (map[int64]stored, error)
	// Reusable maps each hash with a vector in gen to a chunk holding it.
	Reusable(ctx context.Context, gen int, hashes []string) (map[string]int64, error)
	// Apply writes puts then deletes ids in one transaction, refusing with
	// errGenerationMoved when gen is no longer current.
	Apply(ctx context.Context, gen int, puts []put, deletes []int64) error
	// Page lists stored chunk ids after after, ascending; team "" is every team.
	Page(ctx context.Context, team string, after int64, n int) ([]int64, error)
	Dense(ctx context.Context, gen int, q Query, vec []float32) ([]Hit, error)
	Close()
}
