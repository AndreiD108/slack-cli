package auth

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/failure"
)

func newTestStore(t *testing.T) *Store {
	t.Helper()
	return NewStore(StoreOptions{Dir: filepath.Join(t.TempDir(), "conf"), Machines: testMachine})
}

var sharedVerifier = func() ConsentVerifier {
	v, err := NewConsentVerifier(rand.Reader, "consent-1")
	if err != nil {
		panic(err)
	}
	return v
}()

func testLogin(name, team, user string) Login {
	return Login{
		Name: name, Workspace: name + ".slack.com", TeamID: team, UserID: user,
		XOXC: "xoxc-" + name, XOXD: "xoxd-" + name, Generation: 1, Consent: sharedVerifier, SyncEnabled: true,
	}
}

func TestStoreMissingFileIsEmptyRegistry(t *testing.T) {
	s := newTestStore(t)
	reg, err := s.Load(t.Context())
	require.NoError(t, err)
	assert.Empty(t, reg.Logins)
	_, err = os.Stat(s.dir)
	require.ErrorIs(t, err, fs.ErrNotExist, "Load creates nothing")
}

func TestStoreRoundTripAndPermissions(t *testing.T) {
	s := newTestStore(t)
	reg, err := s.Update(t.Context(), func(r *Registry) error {
		r.Logins = append(r.Logins, testLogin("acme", "T1", "U1"))
		r.Active = "acme"
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, uint64(1), reg.Revision)

	dir, err := os.Stat(s.dir)
	require.NoError(t, err)
	assert.Equal(t, fs.FileMode(0o700), dir.Mode().Perm())
	file, err := os.Stat(s.Path())
	require.NoError(t, err)
	assert.Equal(t, fs.FileMode(0o600), file.Mode().Perm())
	raw, err := os.ReadFile(s.Path())
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "xoxc-acme")
	assert.NotContains(t, string(raw), `"user_id"`)

	got, err := s.Load(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "acme", got.Active)
	assert.Equal(t, "xoxd-acme", got.Find("acme").XOXD)
	entries, _ := os.ReadDir(s.dir)
	assert.Len(t, entries, 1, "no temp files left")
}

func TestStoreNoChangeSkipsWrite(t *testing.T) {
	s := newTestStore(t)
	_, err := s.Update(t.Context(), func(*Registry) error { return ErrNoChange })
	require.NoError(t, err)
	_, err = os.Stat(s.Path())
	require.ErrorIs(t, err, fs.ErrNotExist)
}

func TestStoreFailedRenameKeepsRegistry(t *testing.T) {
	s := newTestStore(t)
	_, err := s.Update(t.Context(), func(r *Registry) error {
		r.Logins = append(r.Logins, testLogin("acme", "T1", "U1"))
		return nil
	})
	require.NoError(t, err)
	s.rename = func(string, string) error { return errors.New("disk full") }
	_, err = s.Update(t.Context(), func(r *Registry) error {
		r.Logins = nil
		return nil
	})
	require.Error(t, err)
	got, err := s.Load(t.Context())
	require.NoError(t, err)
	assert.Len(t, got.Logins, 1)
	entries, _ := os.ReadDir(s.dir)
	assert.Len(t, entries, 1, "temp file removed")
}

func TestStoreConcurrentUpdatesKeepEveryWrite(t *testing.T) {
	s := newTestStore(t)
	const n = 8
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			other := NewStore(StoreOptions{Dir: s.dir, Machines: testMachine})
			_, err := other.Update(t.Context(), func(r *Registry) error {
				name := fmt.Sprintf("w%d", i)
				r.Logins = append(r.Logins, testLogin(name, "T"+name, "U1"))
				return nil
			})
			assert.NoError(t, err)
		})
	}
	wg.Wait()
	reg, err := s.Load(t.Context())
	require.NoError(t, err)
	assert.Len(t, reg.Logins, n)
	assert.Equal(t, uint64(n), reg.Revision)
}

func TestStoreUnreadableRegistryIsAuthFailure(t *testing.T) {
	s := newTestStore(t)
	_, err := s.Update(t.Context(), func(r *Registry) error {
		r.Logins = append(r.Logins, testLogin("acme", "T1", "U1"))
		return nil
	})
	require.NoError(t, err)

	moved := NewStore(StoreOptions{Dir: s.dir, Machines: fakeMachine{id: MachineID{Source: sourceLinuxMachineID, Value: "other"}}})
	_, err = moved.Load(t.Context())
	f := failure.From(err)
	assert.Equal(t, failure.Auth, f.Class)
	assert.Contains(t, f.NextStep, s.Path())

	require.NoError(t, os.WriteFile(s.Path(), []byte("garbage"), 0o600))
	_, err = s.Load(t.Context())
	assert.Equal(t, failure.Auth, failure.From(err).Class)
}

func TestStoreRejectsInvalidRegistry(t *testing.T) {
	s := newTestStore(t)
	_, err := s.Update(t.Context(), func(r *Registry) error {
		r.Logins = append(r.Logins, testLogin("acme", "T1", "U1"), testLogin("other", "T1", "U2"))
		return nil
	})
	require.Error(t, err, "two logins for one team")
	assert.Equal(t, failure.Internal, failure.From(err).Class)
}
