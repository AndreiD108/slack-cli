// Package store is the daemon's content database: one SQLite file in WAL
// mode with a single writer, pooled readers, forward-only migrations, and
// the durable pending_changes queue that feeds the search index.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
	_ "modernc.org/sqlite" // registers the "sqlite" driver

	"github.com/AndreiD108/slack-cli/internal/failure"
)

// FileName is the database file inside the data directory.
const FileName = "slack.db"

const busyTimeout = 5 * time.Second

// Options configure Open.
type Options struct {
	// Dir is the data directory from config.Resolve.
	Dir string
	// Now is the clock for local timestamps; default time.Now.
	Now func() time.Time
	// Log receives migration progress; default discards.
	Log *slog.Logger
}

// Store is the open database. The daemon owns the only one.
type Store struct {
	path   string
	now    func() time.Time
	log    *slog.Logger
	writer *sql.DB // one connection; every write goes through writeMu
	reader *sql.DB // query_only pool
	lock   *os.File

	writeMu  sync.Mutex
	changed  chan struct{} // pending_changes signal, buffered 1
	coverage broadcast     // coverage state changes
	journal  broadcast     // retained journal changes
}

// Open creates or opens the database, checks FTS5, and migrates it to the
// binary's schema version.
func Open(ctx context.Context, opts Options) (*Store, error) {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Log == nil {
		opts.Log = slog.New(slog.DiscardHandler)
	}
	path, err := prepareFile(opts.Dir)
	if err != nil {
		return nil, err
	}
	lock, err := lockArchive(path)
	if err != nil {
		return nil, err
	}
	s := &Store{path: path, now: opts.Now, log: opts.Log, lock: lock, changed: make(chan struct{}, 1)}
	if s.writer, err = openDB(path, 1, "journal_mode(WAL)", "synchronous(NORMAL)"); err != nil {
		_ = lock.Close()
		return nil, err
	}
	if s.reader, err = openDB(path, 0, "query_only(1)"); err != nil {
		_ = s.writer.Close()
		_ = lock.Close()
		return nil, err
	}
	if err := s.init(ctx); err != nil {
		_ = s.Close()
		return nil, err
	}
	// Drain on start: a crash between commit and signal leaves rows behind.
	s.signal()
	return s, nil
}

func (s *Store) init(ctx context.Context) error {
	if err := checkFTS5(ctx, s.writer); err != nil {
		return err
	}
	if err := migrate(ctx, s.writer, migrations, s.log); err != nil {
		return err
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if err := os.Chmod(s.path+suffix, 0o600); err != nil && !errors.Is(err, os.ErrNotExist) {
			return storeFailure("cannot restrict the database file permissions", err)
		}
	}
	return nil
}

// Close closes both pools, then releases the archive lock. Callers stop
// every writer and reader first.
func (s *Store) Close() error {
	return errors.Join(s.reader.Close(), s.writer.Close(), s.lock.Close())
}

// lockArchive takes the archive's exclusive lock (<db>.lock, flock), held
// until Close. The socket lock does not cover two daemons with different
// sockets sharing one data directory.
func lockArchive(dbPath string) (*os.File, error) {
	f, err := os.OpenFile(dbPath+".lock", os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, storeFailure("cannot open the archive lock", err)
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, unix.EWOULDBLOCK) {
			dir := filepath.Dir(dbPath)
			return nil, failure.New(failure.Daemon,
				fmt.Sprintf("another slack-cli daemon owns the archive in %s", dir),
				"stop the other daemon, or give this one its own SLACK_CLI_DATA_DIR; only one daemon may use an archive").
				WithDetails(map[string]any{"data_dir": dir})
		}
		return nil, storeFailure("cannot lock the archive", err)
	}
	return f, nil
}

// Reader is the read pool for queries. It refuses writes.
func (s *Store) Reader() *sql.DB { return s.reader }

// Path is the database file path.
func (s *Store) Path() string { return s.path }

func openDB(path string, maxConns int, pragmas ...string) (*sql.DB, error) {
	q := url.Values{}
	for _, p := range append([]string{
		fmt.Sprintf("busy_timeout(%d)", busyTimeout.Milliseconds()),
		"foreign_keys(1)",
	}, pragmas...) {
		q.Add("_pragma", p)
	}
	q.Set("_txlock", "immediate")
	// SQLite decodes %XX in file: URIs; a raw '?', '#', or '%' in the path
	// would otherwise change the file or its options.
	db, err := sql.Open("sqlite", "file:"+(&url.URL{Path: path}).EscapedPath()+"?"+q.Encode())
	if err != nil {
		return nil, storeFailure("cannot open the database", err)
	}
	if maxConns > 0 {
		db.SetMaxOpenConns(maxConns)
	}
	return db, nil
}

// prepareFile makes the data directory private and creates the database
// file owner-only before SQLite opens it.
func prepareFile(dir string) (string, error) {
	fi, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return "", storeFailure("cannot create the data directory", err)
		}
		fi, err = os.Lstat(dir)
	}
	if err != nil {
		return "", storeFailure("cannot inspect the data directory", err)
	}
	if !fi.IsDir() {
		return "", failure.New(failure.Usage,
			fmt.Sprintf("data directory %s is not a directory", dir),
			"point SLACK_CLI_DATA_DIR at a directory you own, then start the daemon again").
			WithDetails(map[string]any{"data_dir": dir})
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Getuid() {
		return "", failure.New(failure.Usage,
			fmt.Sprintf("data directory %s belongs to another user", dir),
			"point SLACK_CLI_DATA_DIR at a directory you own, then start the daemon again").
			WithDetails(map[string]any{"data_dir": dir})
	}
	if fi.Mode().Perm() != 0o700 {
		if err := os.Chmod(dir, 0o700); err != nil {
			return "", storeFailure("cannot make the data directory private", err)
		}
	}
	path := filepath.Join(dir, FileName)
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return "", storeFailure("cannot create the database file", err)
	}
	if err := errors.Join(f.Chmod(0o600), f.Close()); err != nil {
		return "", storeFailure("cannot restrict the database file permissions", err)
	}
	return path, nil
}

// checkFTS5 proves the driver was built with FTS5; search depends on it.
func checkFTS5(ctx context.Context, db *sql.DB) error {
	_, err := db.ExecContext(ctx, "CREATE VIRTUAL TABLE temp.fts5_probe USING fts5(x)")
	if err == nil {
		_, err = db.ExecContext(ctx, "DROP TABLE temp.fts5_probe")
	}
	if ctx.Err() != nil {
		return failure.From(ctx.Err())
	}
	if err != nil {
		return failure.Wrap(failure.Internal, "the SQLite driver in this build has no FTS5 support",
			"reinstall slack-cli from a release build; this binary cannot run the daemon", err)
	}
	return nil
}

func storeFailure(message string, err error) error {
	return failure.Wrap(failure.Internal, message+": "+err.Error(),
		"check the data directory (`slack-cli paths`) is writable by you, then start the daemon again", err)
}
