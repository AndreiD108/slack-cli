package session

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestLocalWorkersIgnoreSyncAndExpiryButDrainOnHalt(t *testing.T) {
	rt := &Runtime{}
	l := login(1)
	l.SyncEnabled = false
	rt.apply(l, nil)
	started := make(chan struct{}, 2)
	stopped := make(chan struct{}, 2)
	release := make(chan struct{})
	services := []namedService{{name: "local", run: func(ctx context.Context, _ *Runtime) error {
		started <- struct{}{}
		<-ctx.Done()
		stopped <- struct{}{}
		<-release
		return ctx.Err()
	}}}
	rt.startLocal(t.Context(), services, func(string, error) {})
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("sync-off local service did not start")
	}
	require.True(t, rt.expire(1, "invalid_auth"))
	require.Empty(t, stopped)
	done := rt.halt()
	<-stopped
	require.False(t, closed(done))
	rt.startLocal(t.Context(), services, func(string, error) {})
	require.Empty(t, started)
	close(release)
	<-done
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("expired local service did not restart")
	}
	<-rt.halt()
}
