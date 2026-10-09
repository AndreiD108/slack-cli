package auth

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/AndreiD108/slack-cli/internal/failure"
)

const (
	registryFile    = "registry.json"
	maxRegistrySize = 1 << 20
	lockRetry       = 10 * time.Millisecond
)

// ErrNoChange returned from an Update callback skips the write.
var ErrNoChange = errors.New("auth: no change")

// StoreOptions configure a Store. Dir is required.
type StoreOptions struct {
	Dir      string // the configuration directory; created 0700
	Machines MachineResolver
	Random   io.Reader
}

// Store reads and writes the encrypted registry file. Readers need no lock:
// writes replace the file atomically. Writers serialize on a flock of Dir.
type Store struct {
	dir      string
	machines MachineResolver
	random   io.Reader
	rename   func(oldpath, newpath string) error
}

// NewStore builds a Store; it touches nothing on disk.
func NewStore(opts StoreOptions) *Store {
	s := &Store{dir: opts.Dir, machines: opts.Machines, random: opts.Random, rename: os.Rename}
	if s.machines == nil {
		s.machines = SystemMachine{}
	}
	if s.random == nil {
		s.random = rand.Reader
	}
	return s
}

// Path is the registry file.
func (s *Store) Path() string { return filepath.Join(s.dir, registryFile) }

// Load returns the registry, or an empty one when no file exists yet.
func (s *Store) Load(ctx context.Context) (*Registry, error) {
	reg, _, err := s.read(ctx)
	return reg, err
}

// Update runs fn on the current registry under the write lock and installs
// the result. fn returning ErrNoChange skips the write; any other error
// aborts with nothing written. Returns the registry as installed.
func (s *Store) Update(ctx context.Context, fn func(*Registry) error) (*Registry, error) {
	if err := s.ensureDir(); err != nil {
		return nil, err
	}
	unlock, err := s.lock(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()

	reg, machine, err := s.read(ctx)
	if err != nil {
		return nil, err
	}
	if err := fn(reg); err != nil {
		if errors.Is(err, ErrNoChange) {
			return reg, nil
		}
		return nil, err
	}
	if machine.Source == "" {
		if machine, err = s.machines.Preferred(ctx); err != nil {
			return nil, failure.Wrap(failure.Internal, "cannot read this machine's identity to encrypt the login registry",
				"report it with this error; slack-cli supports Linux and macOS", err).
				WithDetails(map[string]any{"cause": err.Error()})
		}
	}
	reg.Revision++
	payload, err := encodeRegistry(reg)
	if err != nil {
		return nil, failure.Wrap(failure.Internal, "refusing to write an invalid login registry",
			"report it with this error", err).WithDetails(map[string]any{"cause": err.Error()})
	}
	sealed, err := seal(s.random, machine, payload)
	if err != nil {
		return nil, failure.From(err)
	}
	if err := s.install(sealed); err != nil {
		return nil, failure.Wrap(failure.Internal, "cannot write the login registry", "check the configuration directory's permissions and free space", err).
			WithDetails(map[string]any{"path": s.Path(), "cause": err.Error()})
	}
	return reg, nil
}

// read returns the registry and the identity it was sealed with (zero when
// there is no file yet).
func (s *Store) read(ctx context.Context) (*Registry, MachineID, error) {
	f, err := os.Open(s.Path())
	if errors.Is(err, fs.ErrNotExist) {
		return &Registry{Version: registryVersion, Logins: []Login{}}, MachineID{}, nil
	}
	if err != nil {
		return nil, MachineID{}, s.unreadable(err)
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxRegistrySize+1))
	if err != nil {
		return nil, MachineID{}, s.unreadable(err)
	}
	if len(data) > maxRegistrySize {
		return nil, MachineID{}, s.unreadable(fmt.Errorf("%w: larger than %d bytes", errMalformed, maxRegistrySize))
	}
	plain, machine, err := open(ctx, s.machines, data)
	if err != nil {
		return nil, MachineID{}, s.unreadable(err)
	}
	reg, err := decodeRegistry(plain)
	if err != nil {
		return nil, MachineID{}, s.unreadable(err)
	}
	return reg, machine, nil
}

func (s *Store) unreadable(err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return failure.From(err)
	}
	details := map[string]any{"path": s.Path(), "cause": err.Error()}
	if errors.Is(err, errUndecryptable) || errors.Is(err, errMalformed) {
		return failure.Wrap(failure.Auth, "the login registry cannot be read: "+err.Error(),
			fmt.Sprintf("ask the human to move %s aside, then log in again with `slack-cli auth login <workspace>`", s.Path()), err).
			WithDetails(details)
	}
	return failure.Wrap(failure.Internal, "cannot open the login registry", "check the configuration directory's permissions", err).
		WithDetails(details)
}

func (s *Store) ensureDir() error {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return failure.Wrap(failure.Internal, "cannot create the configuration directory", "check its parent's permissions", err).
			WithDetails(map[string]any{"path": s.dir, "cause": err.Error()})
	}
	if err := os.Chmod(s.dir, 0o700); err != nil {
		return failure.Wrap(failure.Internal, "cannot make the configuration directory private", "check who owns it", err).
			WithDetails(map[string]any{"path": s.dir, "cause": err.Error()})
	}
	return nil
}

// lock takes an exclusive flock on the directory, retrying until ctx ends.
func (s *Store) lock(ctx context.Context) (func(), error) {
	f, err := os.Open(s.dir)
	if err != nil {
		return nil, failure.From(err)
	}
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() {
				_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
				_ = f.Close()
			}, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			_ = f.Close()
			return nil, failure.From(err)
		}
		select {
		case <-ctx.Done():
			_ = f.Close()
			return nil, failure.From(ctx.Err())
		case <-time.After(lockRetry):
		}
	}
}

// install writes data to a temp file, syncs it, renames it over the
// registry, then syncs the directory.
func (s *Store) install(data []byte) error {
	tmp, err := os.CreateTemp(s.dir, ".registry-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := s.rename(name, s.Path()); err != nil {
		return err
	}
	dir, err := os.Open(s.dir)
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	return dir.Sync()
}
