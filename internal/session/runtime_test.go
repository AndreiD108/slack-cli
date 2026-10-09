package session

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/auth"
)

// slowService exits only after release closes, and records how many of its
// instances ever ran at once.
type slowService struct {
	release chan struct{}
	mu      sync.Mutex
	live    int
	maxLive int
	starts  int
}

func newSlow() *slowService { return &slowService{release: make(chan struct{})} }

func (s *slowService) run(ctx context.Context, _ *Runtime) error {
	s.mu.Lock()
	s.live++
	s.starts++
	s.maxLive = max(s.maxLive, s.live)
	s.mu.Unlock()
	<-ctx.Done()
	<-s.release
	s.mu.Lock()
	s.live--
	s.mu.Unlock()
	return ctx.Err()
}

func (s *slowService) stats() (live, maxLive, starts int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.live, s.maxLive, s.starts
}

func login(generation uint64) *auth.Login {
	return &auth.Login{Name: "acme", Workspace: "acme.slack.com", TeamID: "T1", Generation: generation, SyncEnabled: true}
}

func startRuntime(t *testing.T, svc *slowService) (*Runtime, func()) {
	t.Helper()
	rt := &Runtime{name: "acme"}
	services := []namedService{{name: "slow", run: svc.run}}
	return rt, func() { rt.start(t.Context(), services, func(string, error) {}) }
}

func closed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func TestExpiryBetweenApplyAndStartKeepsServicesStopped(t *testing.T) {
	svc := newSlow()
	close(svc.release)
	rt, start := startRuntime(t, svc)
	run, _ := rt.apply(login(1), nil)
	require.True(t, run)
	require.True(t, rt.expire(1, "invalid_auth"))
	start()
	assert.False(t, rt.Running())
	time.Sleep(20 * time.Millisecond)
	_, _, starts := svc.stats()
	assert.Zero(t, starts)
}

func TestRejectionOfReplacedSessionLeavesServicesRunning(t *testing.T) {
	svc := newSlow()
	close(svc.release)
	rt, start := startRuntime(t, svc)
	run, renewed := rt.apply(login(1), nil)
	require.True(t, run)
	assert.False(t, renewed, "a first session is not a renewal")
	start()
	run, renewed = rt.apply(login(2), nil)
	require.True(t, run, "re-login while running")
	assert.True(t, renewed)
	start()

	assert.False(t, rt.expire(1, "invalid_auth"))
	assert.True(t, rt.Running())
	assert.NoError(t, rt.Expired())
}

func TestHaltWaitsForSlowWorkersAndRestartDoesNotOverlap(t *testing.T) {
	svc := newSlow()
	rt, start := startRuntime(t, svc)
	run, _ := rt.apply(login(1), nil)
	require.True(t, run)
	start()
	require.Eventually(t, func() bool { live, _, _ := svc.stats(); return live == 1 }, time.Second, time.Millisecond)

	first := rt.halt()
	again := rt.halt()
	assert.False(t, closed(first))
	assert.False(t, closed(again), "a second halt still tracks the exiting workers")

	start()
	time.Sleep(20 * time.Millisecond)
	_, _, starts := svc.stats()
	assert.Equal(t, 1, starts, "the next run waits for the previous one to exit")

	close(svc.release)
	require.Eventually(t, func() bool { _, _, s := svc.stats(); return s == 2 }, time.Second, time.Millisecond)
	_, maxLive, _ := svc.stats()
	assert.Equal(t, 1, maxLive)
	assert.Eventually(t, func() bool { return closed(first) }, time.Second, time.Millisecond)
}

func TestCloseWaitsForWorkersStoppedByExpiry(t *testing.T) {
	m, am, _ := setup(t)
	svc := newSlow()
	m.Register("slow", svc.run)
	put(t, am, "acme", "T1")
	reload(t, m)
	require.Eventually(t, func() bool { live, _, _ := svc.stats(); return live == 1 }, time.Second, time.Millisecond)

	rt, err := m.Login("acme")
	require.NoError(t, err)
	s, _ := rt.Session(t.Context())
	require.True(t, rt.expire(s.Generation, "invalid_auth"))

	closedCh := make(chan struct{})
	go func() {
		m.Close()
		close(closedCh)
	}()
	time.Sleep(20 * time.Millisecond)
	assert.False(t, closed(closedCh), "Close returned while a stopped worker still ran")
	close(svc.release)
	assert.Eventually(t, func() bool { return closed(closedCh) }, time.Second, time.Millisecond)
}
