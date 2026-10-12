package store

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Size is the archive's bytes on disk: the database file and its WAL.
func (s *Store) Size() (int64, error) {
	var total int64
	for _, p := range []string{s.path, s.path + "-wal"} {
		fi, err := os.Stat(p)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return 0, fmt.Errorf("archive size: %w", err)
		}
		total += fi.Size()
	}
	return total, nil
}

// Compact rebuilds the open archive with VACUUM and truncates the WAL, so
// pages freed by deletes return to the filesystem. It holds the write slot:
// writers wait, readers keep their snapshots. Like Vacuum it needs free space
// of the archive's size.
func (s *Store) Compact(ctx context.Context) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	size, err := s.Size()
	if err != nil {
		return err
	}
	if err := vacuumSpace(filepath.Dir(s.path), size); err != nil {
		return err
	}
	if _, err := s.writer.ExecContext(ctx, "VACUUM"); err != nil {
		return fmt.Errorf("vacuum: %w", err)
	}
	return s.truncateWAL(ctx)
}

// truncateWAL checkpoints and empties the WAL. A reader's snapshot makes the
// checkpoint report busy rather than fail, so it is tried a few times; a WAL
// still busy then is left for SQLite's next automatic checkpoint.
func (s *Store) truncateWAL(ctx context.Context) error {
	for range 20 {
		var busy, logPages, done int
		if err := s.writer.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &logPages, &done); err != nil {
			return fmt.Errorf("wal checkpoint: %w", err)
		}
		if busy == 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	return nil
}
