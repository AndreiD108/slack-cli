package vector

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/AndreiD108/slack-cli/internal/config"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

// schema is created on first connect. Rows are keyed by the archive, so
// archives sharing a database never mix chunk ids.
var schema = []string{
	`CREATE EXTENSION IF NOT EXISTS vector`,
	`CREATE TABLE IF NOT EXISTS generations (
		archive          text PRIMARY KEY,
		generation       integer NOT NULL,
		embedder_changed boolean NOT NULL
	)`,
	`CREATE TABLE IF NOT EXISTS sentinels (
		archive    text NOT NULL,
		generation integer NOT NULL,
		sentinel   integer NOT NULL,
		mode       text NOT NULL CHECK (mode IN ('query', 'chunk')),
		vector     real[] NOT NULL,
		stored_at  timestamptz NOT NULL DEFAULT now(),
		PRIMARY KEY (archive, generation, sentinel, mode)
	)`,
	`CREATE TABLE IF NOT EXISTS chunk_vectors (
		archive           text NOT NULL,
		chunk_id          bigint NOT NULL,
		team_id           text NOT NULL,
		conversation_id   text NOT NULL,
		conversation_kind text NOT NULL,
		tier              text NOT NULL,
		author_ids        text[] NOT NULL,
		ts_min            text NOT NULL,
		ts_max            text NOT NULL,
		hash              text NOT NULL,
		generation        integer NOT NULL,
		embedding         halfvec NOT NULL,
		PRIMARY KEY (archive, chunk_id)
	)`,
	`CREATE INDEX IF NOT EXISTS chunk_vectors_hash ON chunk_vectors (archive, hash, generation)`,
	`CREATE INDEX IF NOT EXISTS chunk_vectors_team ON chunk_vectors (archive, team_id, chunk_id)`,
}

// Schema upgrades can rebuild a populated HNSW index.
const bootstrapTimeout = 15 * time.Minute

// minPGVector is the first pgvector with halfvec and iterative index scans.
var minPGVector = [2]int{0, 8}

// openPG connects to dsn and bootstraps the schema. Its errors are
// *Unavailable with the reason health and search report.
func openPG(ctx context.Context, dsn, archive string) (index, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, &Unavailable{Reason: wire.SemanticConfig, Message: fmt.Sprintf(
			"%s is not a valid Postgres DSN; fix it, then restart the daemon", config.EnvVectorDSN)}
	}
	cfg.MaxConns = 4
	cfg.ConnConfig.ConnectTimeout = 5 * time.Second
	ctx, cancel := context.WithTimeout(ctx, bootstrapTimeout)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, connFailure(err, cfg.ConnConfig.Database)
	}
	if err := bootstrap(ctx, pool); err != nil {
		pool.Close()
		var u *Unavailable
		if errors.As(err, &u) {
			return nil, u
		}
		return nil, connFailure(err, cfg.ConnConfig.Database)
	}
	return &pgIndex{pool: pool, archive: archive}, nil
}

// bootstrap creates the schema under an advisory lock, so two daemons
// sharing the database never race on CREATE ... IF NOT EXISTS.
func bootstrap(ctx context.Context, pool *pgxpool.Pool) error {
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('slack-cli vector schema'))`); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, schema[0]); err != nil {
			return pgvectorMissing(err.Error())
		}
		var version string
		if err := tx.QueryRow(ctx, `SELECT extversion FROM pg_extension WHERE extname = 'vector'`).Scan(&version); err != nil {
			return err
		}
		if !atLeast(version, minPGVector) {
			return pgvectorMissing("installed version is " + version)
		}
		for _, s := range schema[1:] {
			if _, err := tx.Exec(ctx, s); err != nil {
				return fmt.Errorf("create vector schema: %w", err)
			}
		}
		var typmod int
		if err := tx.QueryRow(ctx, `SELECT atttypmod FROM pg_attribute
			WHERE attrelid = 'chunk_vectors'::regclass AND attname = 'embedding'`).Scan(&typmod); err != nil {
			return err
		}
		if typmod != -1 {
			if _, err := tx.Exec(ctx, `DROP INDEX IF EXISTS chunk_vectors_embedding`); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `ALTER TABLE chunk_vectors ALTER COLUMN embedding TYPE halfvec`); err != nil {
				return err
			}
		}
		return nil
	})
}

func (p *pgIndex) EnsureDimensions(ctx context.Context, dimensions int) error {
	ctx, cancel := context.WithTimeout(ctx, bootstrapTimeout)
	defer cancel()
	err := pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('slack-cli vector schema'))`); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, fmt.Sprintf(`CREATE INDEX IF NOT EXISTS chunk_vectors_embedding_%d ON chunk_vectors
			USING hnsw ((embedding::halfvec(%d)) halfvec_cosine_ops) WITH (m = 24, ef_construction = 100)
			WHERE vector_dims(embedding) = %d`, dimensions, dimensions, dimensions))
		return err
	})
	if err != nil {
		return dbFail("prepare dimension index", err)
	}
	return nil
}

func pgvectorMissing(detail string) *Unavailable {
	return &Unavailable{Reason: wire.SemanticPGVectorMissing, Message: fmt.Sprintf(
		"the vector database needs the pgvector extension, version %d.%d or later (%s); "+
			"install it on that Postgres server, the daemon retries on its own", minPGVector[0], minPGVector[1], detail)}
}

func atLeast(version string, want [2]int) bool {
	parts := strings.SplitN(version, ".", 3)
	if len(parts) < 2 {
		return false
	}
	major, err1 := strconv.Atoi(parts[0])
	minor, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil {
		return false
	}
	return major > want[0] || major == want[0] && minor >= want[1]
}

// connFailure maps a connection or schema error to its reason.
func connFailure(err error, database string) *Unavailable {
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "3D000" {
		return &Unavailable{Reason: wire.SemanticDatabaseMissing, Message: fmt.Sprintf(
			"database %q does not exist; create it with `CREATE DATABASE %s` on that Postgres server "+
				"(pgvector must be installed there), the daemon retries on its own", database, database)}
	}
	return &Unavailable{Reason: wire.SemanticDatabaseUnavailable, Message: fmt.Sprintf(
		"cannot use the vector database named by %s (%s); check that Postgres is running and the DSN is right, "+
			"the daemon retries on its own", config.EnvVectorDSN, redact(err))}
}

// redact keeps a Postgres error's class and code, never the DSN.
func redact(err error) string {
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		return "SQLSTATE " + pg.Code + ": " + pg.Message
	}
	var ce *pgconn.ConnectError
	if errors.As(err, &ce) {
		return "connect failed"
	}
	return err.Error()
}
