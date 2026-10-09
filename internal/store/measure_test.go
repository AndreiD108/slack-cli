//go:build measure

package store

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestMeasureMigrationAndVacuum opens the archive copy at
// ~/tmp/slack-cli-measure (destructive: it migrates the copy), timing the
// migrations the copy lacks, then vacuums it and prints the sizes. Re-copy the
// archive before running it again.
func TestMeasureMigrationAndVacuum(t *testing.T) {
	dir := filepath.Join(os.Getenv("HOME"), "tmp", "slack-cli-measure")
	before, err := os.Stat(filepath.Join(dir, FileName))
	require.NoError(t, err)
	start := time.Now()
	s, err := Open(context.Background(), Options{Dir: dir, Log: slog.New(slog.NewTextHandler(os.Stdout, nil))})
	require.NoError(t, err)
	fmt.Printf("open with migrations: %s\n", time.Since(start).Round(time.Millisecond))
	require.NoError(t, s.Close())
	got, err := Vacuum(context.Background(), dir)
	require.NoError(t, err)
	fmt.Printf("vacuum: %d MB → %d MB in %d s (file before the migration: %d MB)\n",
		got.BytesBefore>>20, got.BytesAfter>>20, got.Seconds, before.Size()>>20)
}
