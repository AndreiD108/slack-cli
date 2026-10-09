package store

import (
	"math"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/failure"
)

func TestVacuumRefusals(t *testing.T) {
	ctx := t.Context()
	_, err := Vacuum(ctx, t.TempDir())
	assert.Equal(t, failure.NotFound, failure.From(err).Class, "no archive")

	dir := t.TempDir()
	s := openAt(t, dir)
	_, err = Vacuum(ctx, dir)
	f := failure.From(err)
	assert.Equal(t, failure.Daemon, f.Class, "the open store holds the lock")
	assert.Contains(t, f.NextStep, "`slack-cli vacuum`")
	require.NoError(t, s.Close())

	err = vacuumSpace(dir, math.MaxInt64)
	f = failure.From(err)
	assert.Equal(t, failure.Internal, f.Class)
	assert.Contains(t, f.Message, "bytes free")

	old := t.TempDir()
	db, err := openDB(filepath.Join(old, FileName), 1, "journal_mode(WAL)")
	require.NoError(t, err)
	require.NoError(t, migrate(ctx, db, migrations[:9], nil))
	require.NoError(t, db.Close())
	_, err = Vacuum(ctx, old)
	f = failure.From(err)
	assert.Equal(t, failure.Conflict, f.Class, "an unmigrated archive: the daemon migrates first")
	assert.Equal(t, 9, f.Details["schema_version"])
}

func TestVacuumReturnsFreedPages(t *testing.T) {
	dir := t.TempDir()
	s := openAt(t, dir)
	ctx := t.Context()
	require.NoError(t, s.Write(ctx, func(tx *Tx) error {
		_, err := tx.exec("CREATE TABLE bulk (team_id TEXT, body TEXT)")
		if err != nil {
			return err
		}
		for range 2000 {
			if _, err := tx.exec("INSERT INTO bulk VALUES ('T', zeroblob(4096))"); err != nil {
				return err
			}
		}
		_, err = tx.exec("DROP TABLE bulk")
		return err
	}))
	require.NoError(t, s.Close())
	got, err := Vacuum(ctx, dir)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, FileName), got.Path)
	assert.Less(t, got.BytesAfter, got.BytesBefore, "the dropped table's pages return to the filesystem")
}
