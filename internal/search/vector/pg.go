package vector

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// pgTimeout bounds ordinary database calls, so a stalled server shows up as a
// failure instead of a stuck worker.
const pgTimeout = 30 * time.Second

// pgIndex is the Postgres index of one archive.
type pgIndex struct {
	pool    *pgxpool.Pool
	archive string
}

func (p *pgIndex) Close() { p.pool.Close() }

func (p *pgIndex) Generation(ctx context.Context) (int, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, pgTimeout)
	defer cancel()
	var gen int
	var changed bool
	err := p.pool.QueryRow(ctx, `SELECT generation, embedder_changed FROM generations WHERE archive = $1`,
		p.archive).Scan(&gen, &changed)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, dbFail("read embedding generation", err)
	}
	return gen, changed, nil
}

func (p *pgIndex) Sentinels(ctx context.Context, gen int) ([]sentinel, error) {
	ctx, cancel := context.WithTimeout(ctx, pgTimeout)
	defer cancel()
	rows, err := p.pool.Query(ctx, `SELECT sentinel, mode, vector FROM sentinels
		WHERE archive = $1 AND generation = $2 ORDER BY sentinel, mode`, p.archive, gen)
	if err != nil {
		return nil, dbFail("read sentinels", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (sentinel, error) {
		var s sentinel
		err := r.Scan(&s.ID, &s.Mode, &s.Vector)
		return s, err
	})
	if err != nil {
		return nil, dbFail("read sentinels", err)
	}
	return out, nil
}

func (p *pgIndex) Advance(ctx context.Context, gen int, s []sentinel, changed bool) error {
	ctx, cancel := context.WithTimeout(ctx, pgTimeout)
	defer cancel()
	err := pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO generations (archive, generation, embedder_changed) VALUES ($1, $2, $3)
			ON CONFLICT (archive) DO UPDATE SET generation = excluded.generation,
				embedder_changed = excluded.embedder_changed`, p.archive, gen, changed); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM chunk_vectors WHERE archive = $1`, p.archive); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM sentinels WHERE archive = $1`, p.archive); err != nil {
			return err
		}
		for _, v := range s {
			if _, err := tx.Exec(ctx, `INSERT INTO sentinels (archive, generation, sentinel, mode, vector)
				VALUES ($1, $2, $3, $4, $5)`, p.archive, gen, v.ID, v.Mode, v.Vector); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return dbFail(fmt.Sprintf("store embedding generation %d", gen), err)
	}
	return nil
}

func (p *pgIndex) ClearChanged(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, pgTimeout)
	defer cancel()
	if _, err := p.pool.Exec(ctx, `UPDATE generations SET embedder_changed = false WHERE archive = $1`,
		p.archive); err != nil {
		return dbFail("clear embedder change", err)
	}
	return nil
}

func (p *pgIndex) Stored(ctx context.Context, ids []int64) (map[int64]stored, error) {
	ctx, cancel := context.WithTimeout(ctx, pgTimeout)
	defer cancel()
	rows, err := p.pool.Query(ctx, `SELECT chunk_id, hash, generation, team_id, conversation_id, conversation_kind,
			tier, author_ids, ts_min, ts_max
		FROM chunk_vectors WHERE archive = $1 AND chunk_id = ANY($2)`, p.archive, ids)
	if err != nil {
		return nil, dbFail("read vector rows", err)
	}
	defer rows.Close()
	out := map[int64]stored{}
	for rows.Next() {
		var id int64
		var s stored
		if err := rows.Scan(&id, &s.Hash, &s.Gen, &s.Meta.Team, &s.Meta.Conversation, &s.Meta.Kind, &s.Meta.Tier,
			&s.Meta.Authors, &s.Meta.TSMin, &s.Meta.TSMax); err != nil {
			return nil, dbFail("read vector rows", err)
		}
		out[id] = s
	}
	if err := rows.Err(); err != nil {
		return nil, dbFail("read vector rows", err)
	}
	return out, nil
}

func (p *pgIndex) Reusable(ctx context.Context, gen int, hashes []string) (map[string]int64, error) {
	ctx, cancel := context.WithTimeout(ctx, pgTimeout)
	defer cancel()
	rows, err := p.pool.Query(ctx, `SELECT DISTINCT ON (hash) hash, chunk_id FROM chunk_vectors
		WHERE archive = $1 AND generation = $2 AND hash = ANY($3) ORDER BY hash, chunk_id`, p.archive, gen, hashes)
	if err != nil {
		return nil, dbFail("read reusable vectors", err)
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var h string
		var id int64
		if err := rows.Scan(&h, &id); err != nil {
			return nil, dbFail("read reusable vectors", err)
		}
		out[h] = id
	}
	if err := rows.Err(); err != nil {
		return nil, dbFail("read reusable vectors", err)
	}
	return out, nil
}

// Apply reads every copy's source vector before it writes anything, so a
// source rewritten or deleted in the same batch still lends its old vector.
func (p *pgIndex) Apply(ctx context.Context, gen int, puts []put, deletes []int64) error {
	ctx, cancel := context.WithTimeout(ctx, pgTimeout)
	defer cancel()
	err := pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		var current int
		err := tx.QueryRow(ctx, `SELECT generation FROM generations WHERE archive = $1 FOR SHARE`, p.archive).Scan(&current)
		if err != nil {
			return fmt.Errorf("read embedding generation: %w", err)
		}
		if current != gen {
			return errGenerationMoved{}
		}
		sources, err := p.sources(ctx, tx, gen, puts)
		if err != nil {
			return err
		}
		for _, u := range puts {
			vec := sources[u.From]
			if u.Vector != nil {
				vec = literal(u.Vector)
			} else if vec == "" {
				return errGenerationMoved{}
			}
			if _, err := tx.Exec(ctx, `INSERT INTO chunk_vectors (archive, chunk_id, team_id, conversation_id,
					conversation_kind, tier, author_ids, ts_min, ts_max, hash, generation, embedding)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12::halfvec)`+upsertSet,
				p.archive, u.ChunkID, u.Meta.Team, u.Meta.Conversation, u.Meta.Kind, u.Meta.Tier, nonNil(u.Meta.Authors),
				u.Meta.TSMin, u.Meta.TSMax, u.Hash, gen, vec); err != nil {
				return fmt.Errorf("write vector of chunk %d: %w", u.ChunkID, err)
			}
		}
		if len(deletes) > 0 {
			if _, err := tx.Exec(ctx, `DELETE FROM chunk_vectors WHERE archive = $1 AND chunk_id = ANY($2)`,
				p.archive, deletes); err != nil {
				return fmt.Errorf("delete vectors: %w", err)
			}
		}
		return nil
	})
	var moved errGenerationMoved
	if err == nil || errors.As(err, &moved) {
		return err
	}
	return dbFail("write vectors", err)
}

const upsertSet = ` ON CONFLICT (archive, chunk_id) DO UPDATE SET team_id = excluded.team_id,
	conversation_id = excluded.conversation_id, conversation_kind = excluded.conversation_kind,
	tier = excluded.tier, author_ids = excluded.author_ids, ts_min = excluded.ts_min, ts_max = excluded.ts_max,
	hash = excluded.hash, generation = excluded.generation, embedding = excluded.embedding`

// sources reads, as text, the embeddings that copies take; a source with no
// row in gen is left out.
func (p *pgIndex) sources(ctx context.Context, tx pgx.Tx, gen int, puts []put) (map[int64]string, error) {
	var from []int64
	for _, u := range puts {
		if u.Vector == nil {
			from = append(from, u.From)
		}
	}
	out := map[int64]string{}
	if len(from) == 0 {
		return out, nil
	}
	rows, err := tx.Query(ctx, `SELECT chunk_id, embedding::text FROM chunk_vectors
		WHERE archive = $1 AND generation = $2 AND chunk_id = ANY($3)`, p.archive, gen, from)
	if err != nil {
		return nil, fmt.Errorf("read copied vectors: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var vec string
		if err := rows.Scan(&id, &vec); err != nil {
			return nil, fmt.Errorf("read copied vectors: %w", err)
		}
		out[id] = vec
	}
	return out, rows.Err()
}

func (p *pgIndex) Page(ctx context.Context, team string, after int64, n int) ([]int64, error) {
	ctx, cancel := context.WithTimeout(ctx, pgTimeout)
	defer cancel()
	rows, err := p.pool.Query(ctx, `SELECT chunk_id FROM chunk_vectors
		WHERE archive = $1 AND ($2 = '' OR team_id = $2) AND chunk_id > $3 ORDER BY chunk_id LIMIT $4`,
		p.archive, team, after, n)
	if err != nil {
		return nil, dbFail("list vector rows", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return nil, dbFail("list vector rows", err)
	}
	return ids, nil
}

// literal is pgvector's text form of v, cast to halfvec in SQL.
func literal(v []float32) string {
	var b strings.Builder
	b.Grow(len(v) * 12)
	b.WriteByte('[')
	for i, f := range v {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.FormatFloat(float64(f), 'g', -1, 32))
	}
	b.WriteByte(']')
	return b.String()
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
