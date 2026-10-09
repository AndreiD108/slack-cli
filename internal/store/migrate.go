package store

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/AndreiD108/slack-cli/internal/failure"
)

//go:embed migrations/*.sql
var migrationFS embed.FS

// migration is one numbered schema step, applied in its own transaction.
type migration struct {
	version int
	name    string
	sql     string
}

var migrations = mustLoadMigrations(migrationFS)

// mustLoadMigrations reads NNNN_name.sql files; numbers must run 1..N.
func mustLoadMigrations(fsys fs.FS) []migration {
	files, err := fs.Glob(fsys, "migrations/*.sql")
	if err != nil {
		panic(err)
	}
	var out []migration
	for _, f := range files {
		base := path.Base(f)
		num, _, ok := strings.Cut(base, "_")
		v, err := strconv.Atoi(num)
		if !ok || err != nil || len(num) != 4 {
			panic(fmt.Sprintf("migration %s: name must be NNNN_name.sql", base))
		}
		body, err := fs.ReadFile(fsys, f)
		if err != nil {
			panic(err)
		}
		out = append(out, migration{version: v, name: base, sql: string(body)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].version < out[j].version })
	for i, m := range out {
		if m.version != i+1 {
			panic(fmt.Sprintf("migration %s: expected version %d", m.name, i+1))
		}
	}
	return out
}

// SchemaVersion is the newest schema this binary knows.
func SchemaVersion() int { return len(migrations) }

func migrate(ctx context.Context, db *sql.DB, steps []migration) error {
	if _, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version INTEGER PRIMARY KEY,
		name TEXT NOT NULL,
		applied_at INTEGER NOT NULL
	) STRICT`); err != nil {
		return storeFailure("cannot create the migrations table", err)
	}
	var current int
	if err := db.QueryRowContext(ctx, "SELECT COALESCE(MAX(version), 0) FROM schema_migrations").Scan(&current); err != nil {
		return storeFailure("cannot read the schema version", err)
	}
	if current > len(steps) {
		return failure.New(failure.Internal,
			fmt.Sprintf("the database has schema version %d; this slack-cli knows only up to %d", current, len(steps)),
			"install the newer slack-cli that last ran this daemon, then start it again; downgrading the database is not supported").
			WithDetails(map[string]any{"schema_version": current, "binary_schema_version": len(steps)})
	}
	for _, m := range steps[current:] {
		if err := apply(ctx, db, m); err != nil {
			return storeFailure(fmt.Sprintf("migration %s failed", m.name), err)
		}
	}
	return nil
}

func apply(ctx context.Context, db *sql.DB, m migration) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, m.sql); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO schema_migrations (version, name, applied_at) VALUES (?, ?, ?)",
		m.version, m.name, time.Now().UnixMilli()); err != nil {
		return err
	}
	return tx.Commit()
}
