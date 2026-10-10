package vector

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// maxScanTuples bounds the relaxed iterative HNSW scan, so tight filters
// still fill the candidate list without scanning the whole index.
const maxScanTuples = 20000

// denseTimeout bounds the query, so a stalled database leaves search time
// to answer with the keyword leg.
const denseTimeout = 5 * time.Second

// Dense returns up to q.Limit rows of gen nearest to vec under q's
// filters. The scan is relaxed, so the nearest rows are re-sorted by exact
// distance.
func (p *pgIndex) Dense(ctx context.Context, gen int, q Query, vec []float32) ([]Hit, error) {
	where := []string{"archive = $1", "team_id = $2", "generation = $3", "tier = ANY($4)"}
	where = append(where, "vector_dims(embedding) = "+strconv.Itoa(len(vec)))
	column := "embedding::halfvec(" + strconv.Itoa(len(vec)) + ")"
	args := []any{p.archive, q.TeamID, gen, q.Tiers}
	param := func(v any) string {
		args = append(args, v)
		return "$" + strconv.Itoa(len(args))
	}
	if len(q.Conversations) > 0 {
		where = append(where, "conversation_id = ANY("+param(q.Conversations)+")")
	}
	if len(q.Kinds) > 0 {
		where = append(where, "conversation_kind = ANY("+param(q.Kinds)+")")
	}
	if len(q.Authors) > 0 {
		where = append(where, "author_ids && "+param(q.Authors)+"::text[]")
	}
	if q.Since != "" {
		where = append(where, "ts_max >= "+param(q.Since))
	}
	if q.Until != "" {
		where = append(where, "ts_min <= "+param(q.Until))
	}
	query := param(literal(vec)) + "::halfvec"
	sql := `WITH nearest AS MATERIALIZED (
			SELECT chunk_id, hash, tier, ` + column + ` <=> ` + query + ` AS distance FROM chunk_vectors
			WHERE ` + strings.Join(where, " AND ") + `
			ORDER BY ` + column + ` <=> ` + query + ` LIMIT ` + param(q.Limit) + `
		) SELECT chunk_id, hash, tier, distance FROM nearest ORDER BY distance, chunk_id`
	ctx, cancel := context.WithTimeout(ctx, denseTimeout)
	defer cancel()
	var hits []Hit
	err := pgx.BeginTxFunc(ctx, p.pool, pgx.TxOptions{AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SET LOCAL hnsw.iterative_scan = relaxed_order"); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "SET LOCAL hnsw.max_scan_tuples = "+strconv.Itoa(maxScanTuples)); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, sql, args...)
		if err != nil {
			return err
		}
		hits, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (Hit, error) {
			var h Hit
			err := r.Scan(&h.ChunkID, &h.Hash, &h.Tier, &h.Distance)
			return h, err
		})
		return err
	})
	if err != nil {
		return nil, dbFail("dense query", err)
	}
	return hits, nil
}
