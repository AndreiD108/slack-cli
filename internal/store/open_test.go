package store

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/failure"
)

func openAt(t *testing.T, dir string) *Store {
	t.Helper()
	s, err := Open(t.Context(), Options{Dir: dir})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func openTest(t *testing.T) *Store {
	t.Helper()
	return openAt(t, t.TempDir())
}

// bind binds team to user U1 at generation gen and returns the writer scope.
func bind(t *testing.T, s *Store, team string, gen uint64) Scope {
	t.Helper()
	require.NoError(t, s.Bind(t.Context(), Binding{TeamID: team, Host: team + ".slack.com", Login: "l-" + team, UserID: "U1", Generation: gen}))
	return Scope{TeamID: team, Generation: gen}
}

func write(t *testing.T, s *Store, sc Scope, fn func(*TeamTx) error) {
	t.Helper()
	require.NoError(t, s.WriteTeam(t.Context(), sc, fn))
}

func count(t *testing.T, s *Store, query string, args ...any) int {
	t.Helper()
	var n int
	require.NoError(t, s.Reader().QueryRowContext(t.Context(), query, args...).Scan(&n))
	return n
}

func TestOpenMigratesFromEmpty(t *testing.T) {
	s := openTest(t)
	assert.Equal(t, SchemaVersion(), count(t, s, "SELECT MAX(version) FROM schema_migrations"))
	var mode string
	require.NoError(t, s.Reader().QueryRowContext(t.Context(), "PRAGMA journal_mode").Scan(&mode))
	assert.Equal(t, "wal", mode)
	assert.Equal(t, 1, count(t, s, "PRAGMA foreign_keys"))

	// Reopening applies nothing twice.
	require.NoError(t, s.Close())
	s = openAt(t, filepath.Dir(s.Path()))
	assert.Equal(t, SchemaVersion(), count(t, s, "SELECT COUNT(*) FROM schema_migrations"))
}

func TestOpenPermissions(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	s := openAt(t, dir)
	write(t, s, bind(t, s, "T1", 1), func(*TeamTx) error { return nil })

	fi, err := os.Stat(dir)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o700), fi.Mode().Perm())
	for _, name := range []string{FileName, FileName + "-wal", FileName + "-shm"} {
		fi, err := os.Stat(filepath.Join(dir, name))
		require.NoError(t, err, name)
		assert.Equal(t, os.FileMode(0o600), fi.Mode().Perm(), name)
	}
}

func TestOpenPathWithURICharacters(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a?mode=ro#b%41")
	s := openAt(t, dir)
	write(t, s, bind(t, s, "T1", 1), func(*TeamTx) error { return nil })
	fi, err := os.Stat(filepath.Join(dir, FileName))
	require.NoError(t, err, "the database is the file in the named directory")
	assert.Equal(t, os.FileMode(0o600), fi.Mode().Perm())
	assert.Positive(t, fi.Size())
	_, err = os.Stat(filepath.Join(dir, FileName+"-wal"))
	require.NoError(t, err, "WAL applies: the query string was not swallowed by the path")
}

func TestSecondOpenOfOneArchiveRefused(t *testing.T) {
	dir := t.TempDir()
	s := openAt(t, dir)
	_, err := Open(t.Context(), Options{Dir: dir})
	f := failure.From(err)
	assert.Equal(t, failure.Daemon, f.Class)
	assert.Contains(t, f.Message, "another slack-cli daemon owns the archive")
	require.NoError(t, s.Close())
	openAt(t, dir)
}

func TestPanicInWriteReleasesTheWriter(t *testing.T) {
	s := openTest(t)
	sc := bind(t, s, "T1", 1)
	assert.Panics(t, func() {
		_ = s.WriteTeam(t.Context(), sc, func(tx *TeamTx) error {
			if err := tx.UpsertUser(User{ID: "U1"}); err != nil {
				return err
			}
			panic("boom")
		})
	})
	write(t, s, sc, func(tx *TeamTx) error { return tx.UpsertUser(User{ID: "U2"}) })
	assert.Equal(t, 1, count(t, s, "SELECT COUNT(*) FROM users"), "the panicked write rolled back")
}

func TestOpenRejectsFileAsDataDir(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(path, nil, 0o600))
	_, err := Open(t.Context(), Options{Dir: path})
	assert.Equal(t, failure.Usage, failure.From(err).Class)
}

func TestOpenRefusesNewerSchema(t *testing.T) {
	s := openTest(t)
	_, err := s.writer.ExecContext(t.Context(), "INSERT INTO schema_migrations (version, name, applied_at) VALUES (?, 'future.sql', 0)", SchemaVersion()+1)
	require.NoError(t, err)
	require.NoError(t, s.Close())

	_, err = Open(t.Context(), Options{Dir: filepath.Dir(s.Path())})
	f := failure.From(err)
	assert.Equal(t, failure.Internal, f.Class)
	assert.Contains(t, f.Message, "schema version")
	assert.Contains(t, f.NextStep, "install the newer slack-cli")
	assert.Equal(t, SchemaVersion()+1, f.Details["schema_version"])
}

func TestMigrationsApplyInOrderAndEachIsAtomic(t *testing.T) {
	db, err := openDB(filepath.Join(t.TempDir(), "m.db"), 1)
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	ctx := context.Background()
	steps := mustLoadMigrations(fstest.MapFS{
		"migrations/0001_a.sql": {Data: []byte("CREATE TABLE a (x INTEGER);")},
		"migrations/0002_b.sql": {Data: []byte("CREATE TABLE b (x INTEGER); INSERT INTO nope VALUES (1);")},
	}, nil)
	require.Error(t, migrate(ctx, db, steps, nil))
	var v int
	require.NoError(t, db.QueryRowContext(ctx, "SELECT MAX(version) FROM schema_migrations").Scan(&v))
	assert.Equal(t, 1, v)
	err = db.QueryRowContext(ctx, "SELECT COUNT(*) FROM b").Scan(&v)
	assert.Error(t, err, "the failed migration's table must be rolled back")
}

func TestMigrationNamesMustBeContiguous(t *testing.T) {
	assert.Panics(t, func() {
		mustLoadMigrations(fstest.MapFS{"migrations/0002_b.sql": {Data: []byte("SELECT 1;")}}, nil)
	})
	assert.Panics(t, func() {
		mustLoadMigrations(fstest.MapFS{"migrations/1_b.sql": {Data: []byte("SELECT 1;")}}, nil)
	})
	assert.Panics(t, func() {
		mustLoadMigrations(fstest.MapFS{"migrations/0001_a.sql": {Data: []byte("SELECT 1;")}}, map[int]goStep{2: backfillMessageContent})
	}, "a Go step needs its file")
}

func TestFTS5Available(t *testing.T) {
	db, err := openDB(filepath.Join(t.TempDir(), "f.db"), 1)
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	require.NoError(t, checkFTS5(t.Context(), db))

	// The probe failing is reported as internal with a reinstall step.
	_, err = db.ExecContext(t.Context(), "CREATE TEMP TABLE fts5_probe (x)")
	require.NoError(t, err)
	f := failure.From(checkFTS5(t.Context(), db))
	assert.Equal(t, failure.Internal, f.Class)
	assert.Contains(t, f.Message, "FTS5")
}

func TestReaderRefusesWrites(t *testing.T) {
	s := openTest(t)
	_, err := s.Reader().ExecContext(t.Context(), "INSERT INTO workspaces (team_id, host, updated_at) VALUES ('T', 'h', 0)")
	require.Error(t, err)
	var n sql.NullInt64
	require.NoError(t, s.Reader().QueryRowContext(t.Context(), "SELECT COUNT(*) FROM workspaces").Scan(&n))
	assert.Equal(t, int64(0), n.Int64)
}
