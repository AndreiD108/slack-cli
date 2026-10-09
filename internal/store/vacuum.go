package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"

	"github.com/AndreiD108/slack-cli/internal/config"
	"github.com/AndreiD108/slack-cli/internal/failure"
)

// VacuumResult is `slack-cli vacuum`'s document: the archive file's size
// before and after, in bytes.
type VacuumResult struct {
	Path        string `json:"path"`
	BytesBefore int64  `json:"bytes_before"`
	BytesAfter  int64  `json:"bytes_after"`
	Seconds     int64  `json:"seconds"`
}

// Vacuum rebuilds the archive file so the pages a migration freed return to
// the filesystem. It takes the archive lock (refusing while a daemon holds
// it), requires the schema to be this binary's (the daemon migrates, vacuum
// does not), and needs free space of at least the file's size on its
// filesystem, since VACUUM writes a full copy.
func Vacuum(ctx context.Context, dir string) (VacuumResult, error) {
	path := filepath.Join(dir, FileName)
	fi, err := os.Stat(path)
	if err != nil {
		return VacuumResult{}, failure.Wrap(failure.NotFound, "no archive at "+path,
			"check `slack-cli paths`; the daemon creates the archive on its first start", err)
	}
	lock, err := lockArchive(path)
	if err != nil {
		var f *failure.Error
		if errors.As(err, &f) && f.Class == failure.Daemon {
			return VacuumResult{}, failure.New(failure.Daemon, "the daemon holds the archive in "+dir+"; vacuum needs it stopped",
				config.VacuumStep()).WithDetails(map[string]any{"data_dir": dir})
		}
		return VacuumResult{}, err
	}
	defer func() { _ = lock.Close() }()
	if err := vacuumSpace(dir, fi.Size()); err != nil {
		return VacuumResult{}, err
	}
	db, err := openDB(path, 1)
	if err != nil {
		return VacuumResult{}, err
	}
	closed := false
	defer func() {
		if !closed {
			_ = db.Close()
		}
	}()
	var version int
	if err := db.QueryRowContext(ctx, "SELECT COALESCE(MAX(version), 0) FROM schema_migrations").Scan(&version); err != nil {
		return VacuumResult{}, storeFailure("cannot read the schema version", err)
	}
	if version != SchemaVersion() {
		return VacuumResult{}, failure.New(failure.Conflict,
			fmt.Sprintf("the archive has schema version %d and this slack-cli expects %d; the daemon migrates it on start", version, SchemaVersion()),
			"start the daemon with this version, let it finish migrating (its log says), then "+config.VacuumStep()).
			WithDetails(map[string]any{"schema_version": version, "binary_schema_version": SchemaVersion()})
	}
	start := time.Now()
	if _, err := db.ExecContext(ctx, "VACUUM"); err != nil {
		if ctx.Err() != nil {
			return VacuumResult{}, failure.From(ctx.Err())
		}
		return VacuumResult{}, storeFailure("vacuum failed", err)
	}
	// In WAL mode the file shrinks at the checkpoint, which the last
	// connection's close runs.
	closed = true
	if err := db.Close(); err != nil {
		return VacuumResult{}, storeFailure("vacuum failed", err)
	}
	after, err := os.Stat(path)
	if err != nil {
		return VacuumResult{}, storeFailure("cannot inspect the archive", err)
	}
	return VacuumResult{Path: path, BytesBefore: fi.Size(), BytesAfter: after.Size(), Seconds: int64(time.Since(start).Seconds())}, nil
}

// vacuumSpace refuses when the filesystem has less free space than need.
func vacuumSpace(dir string, need int64) error {
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return storeFailure("cannot read the free space of "+dir, err)
	}
	free := int64(st.Bavail) * int64(st.Bsize) //nolint:unconvert // Bsize is int32 on darwin
	if free < need {
		return failure.New(failure.Internal,
			fmt.Sprintf("vacuum needs %d bytes free on the filesystem of %s and %d are available", need, dir, free),
			fmt.Sprintf("free at least %d bytes there, then run `slack-cli vacuum` again", need-free)).
			WithDetails(map[string]any{"data_dir": dir, "needed_bytes": need, "available_bytes": free})
	}
	return nil
}
