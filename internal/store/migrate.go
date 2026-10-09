package store

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"log/slog"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/AndreiD108/slack-cli/internal/failure"
)

//go:embed migrations/*.sql
var migrationFS embed.FS

// migration is one numbered schema step: an optional Go step, then the SQL
// file, whose transaction also records the version. The Go step manages its
// own transactions and resumes after an interrupted run, since the version
// is recorded only once the SQL after it commits.
type migration struct {
	version int
	name    string
	sql     string
	run     goStep
}

// goStep is a migration's Go step; log is never nil.
type goStep func(ctx context.Context, db *sql.DB, log *slog.Logger) error

// goSteps are the Go steps by version.
var goSteps = map[int]goStep{
	11: backfillMessageContent,
}

var migrations = mustLoadMigrations(migrationFS, goSteps)

// mustLoadMigrations reads NNNN_name.sql files; numbers must run 1..N and
// every Go step must have a file.
func mustLoadMigrations(fsys fs.FS, steps map[int]goStep) []migration {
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
		out = append(out, migration{version: v, name: base, sql: string(body), run: steps[v]})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].version < out[j].version })
	for i, m := range out {
		if m.version != i+1 {
			panic(fmt.Sprintf("migration %s: expected version %d", m.name, i+1))
		}
	}
	for v := range steps {
		if v < 1 || v > len(out) {
			panic(fmt.Sprintf("migration %d has a Go step and no file", v))
		}
	}
	return out
}

// SchemaVersion is the newest schema this binary knows.
func SchemaVersion() int { return len(migrations) }

func migrate(ctx context.Context, db *sql.DB, steps []migration, log *slog.Logger) error {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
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
		if err := apply(ctx, db, m, log); err != nil {
			return storeFailure(fmt.Sprintf("migration %s failed", m.name), err)
		}
	}
	return nil
}

func apply(ctx context.Context, db *sql.DB, m migration, log *slog.Logger) error {
	if m.run != nil {
		if err := m.run(ctx, db, log); err != nil {
			return err
		}
	}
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
