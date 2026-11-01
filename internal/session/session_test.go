package session

import (
	"context"
	"crypto/rand"
	"io"
	"log/slog"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/auth"
	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
	"github.com/AndreiD108/slack-cli/internal/store"
)

type machine struct{}

var machineID = auth.MachineID{Source: "linux-machine-id", Value: "session-test"}

func (machine) Preferred(context.Context) (auth.MachineID, error)      { return machineID, nil }
func (machine) Pinned(context.Context, string) (auth.MachineID, error) { return machineID, nil }

var verifier = func() auth.ConsentVerifier {
	v, err := auth.NewConsentVerifier(rand.Reader, "yes")
	if err != nil {
		panic(err)
	}
	return v
}()

// tracker counts running service instances per login.
type tracker struct {
	mu      sync.Mutex
	running map[string]int
	starts  map[string]int
}

func (tr *tracker) service(ctx context.Context, rt *Runtime) error {
	tr.mu.Lock()
	tr.running[rt.Name()]++
	tr.starts[rt.Name()]++
	tr.mu.Unlock()
	<-ctx.Done()
	tr.mu.Lock()
	tr.running[rt.Name()]--
	tr.mu.Unlock()
	return ctx.Err()
}

func (tr *tracker) count(name string) (running, starts int) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	return tr.running[name], tr.starts[name]
}

func setup(t *testing.T) (*Manager, *auth.Manager, *tracker) {
	t.Helper()
	am := auth.NewManager(auth.NewStore(auth.StoreOptions{Dir: filepath.Join(t.TempDir(), "c"), Machines: machine{}}))
	db, err := store.Open(t.Context(), store.Options{Dir: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	m := New(ctx, Options{Auth: am, Store: db, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	t.Cleanup(func() {
		cancel()
		m.Close()
	})
	tr := &tracker{running: map[string]int{}, starts: map[string]int{}}
	m.Register("tracker", tr.service)
	return m, am, tr
}

func put(t *testing.T, am *auth.Manager, name, team string) {
	t.Helper()
	_, err := am.Put(t.Context(), auth.NewLogin{
		Name: name, Workspace: name + ".slack.com", TeamID: team, UserID: "U1",
		XOXC: "xoxc-" + name, XOXD: "xoxd-" + name, Consent: verifier,
	})
	require.NoError(t, err)
}

func reload(t *testing.T, m *Manager) {
	t.Helper()
	_, err := m.Reload(t.Context())
	require.NoError(t, err)
}

func waitRunning(t *testing.T, tr *tracker, name string, want int) {
	t.Helper()
	require.Eventually(t, func() bool { r, _ := tr.count(name); return r == want }, 2*time.Second, 5*time.Millisecond)
}

func TestServicesFollowLifecycle(t *testing.T) {
	m, am, tr := setup(t)
	ctx := t.Context()

	put(t, am, "acme", "T1")
	reload(t, m)
	waitRunning(t, tr, "acme", 1)
	rt, err := m.Login("")
	require.NoError(t, err)
	assert.Equal(t, "acme", rt.Name())

	reload(t, m)
	_, starts := tr.count("acme")
	assert.Equal(t, 1, starts, "reload without change keeps services")

	_, _, err = am.SetSync(ctx, "acme", false, auth.SyncSettings{})
	require.NoError(t, err)
	reload(t, m)
	waitRunning(t, tr, "acme", 0)
	_, err = m.Login("acme")
	require.NoError(t, err, "a disabled login still serves commands")

	_, _, err = am.SetSync(ctx, "acme", true, auth.SyncSettings{})
	require.NoError(t, err)
	reload(t, m)
	waitRunning(t, tr, "acme", 1)

	m.expire(rt, &slackapi.SessionInvalidError{Method: "auth.test", Code: "invalid_auth", Generation: 1})
	waitRunning(t, tr, "acme", 0)
	_, err = m.Login("acme")
	f := failure.From(err)
	assert.Equal(t, failure.Auth, f.Class)
	assert.Contains(t, f.NextStep, "slack-cli auth login acme.slack.com")

	reload(t, m)
	waitRunning(t, tr, "acme", 0)
	_, err = m.Login("acme")
	require.Error(t, err, "expiry survives a reload before the registry write")
	m.wg.Wait()
	reg, err := am.Load(ctx)
	require.NoError(t, err)
	require.NotNil(t, reg.Find("acme").Expired)

	put(t, am, "acme", "T1")
	reload(t, m)
	waitRunning(t, tr, "acme", 1)
	rt, err = m.Login("acme")
	require.NoError(t, err)
	s, _ := rt.Session(ctx)
	reg, err = am.Load(ctx)
	require.NoError(t, err)
	assert.Equal(t, reg.Find("acme").Generation, s.Generation)

	_, _, err = am.Remove(ctx, "acme", func(*auth.Login) error { return nil })
	require.NoError(t, err)
	reload(t, m)
	waitRunning(t, tr, "acme", 0)
	_, err = m.Login("acme")
	assert.Equal(t, failure.NotFound, failure.From(err).Class)
}

func TestReloginWhileRunningRestartsServices(t *testing.T) {
	m, am, tr := setup(t)
	put(t, am, "acme", "T1")
	put(t, am, "beta", "T2")
	reload(t, m)
	waitRunning(t, tr, "acme", 1)
	waitRunning(t, tr, "beta", 1)

	put(t, am, "acme", "T1")
	reload(t, m)
	waitRunning(t, tr, "acme", 1)
	_, starts := tr.count("acme")
	assert.Equal(t, 2, starts, "a new session restarts the login's services under its generation")
	_, starts = tr.count("beta")
	assert.Equal(t, 1, starts, "other logins keep running")

	var names []string
	for _, rt := range m.Logins() {
		names = append(names, rt.Name())
	}
	assert.Equal(t, []string{"acme", "beta"}, names)
}

func TestStaleRejectionIsIgnored(t *testing.T) {
	m, am, tr := setup(t)
	put(t, am, "acme", "T1")
	put(t, am, "acme", "T1")
	reload(t, m)
	waitRunning(t, tr, "acme", 1)
	rt, err := m.Login("acme")
	require.NoError(t, err)

	m.expire(rt, &slackapi.SessionInvalidError{Code: "invalid_auth", Generation: 1})
	_, err = m.Login("acme")
	require.NoError(t, err)
	r, _ := tr.count("acme")
	assert.Equal(t, 1, r)
}

func TestCloseStopsEveryLogin(t *testing.T) {
	m, am, tr := setup(t)
	put(t, am, "acme", "T1")
	put(t, am, "beta", "T2")
	reload(t, m)
	waitRunning(t, tr, "acme", 1)
	waitRunning(t, tr, "beta", 1)
	m.Close()
	r1, _ := tr.count("acme")
	r2, _ := tr.count("beta")
	assert.Equal(t, 0, r1+r2)
}

func TestVerify(t *testing.T) {
	m, am, _ := setup(t)
	put(t, am, "acme", "T1")
	reload(t, m)

	require.NoError(t, m.Verify(t.Context(), "", "yes"))
	start := time.Now()
	err := m.Verify(t.Context(), "acme", "no")
	assert.Equal(t, failure.Consent, failure.From(err).Class)
	assert.GreaterOrEqual(t, time.Since(start), consentFailureDelay)
	assert.Equal(t, failure.NotFound, failure.From(m.Verify(t.Context(), "nope", "yes")).Class)
}

func TestUnreadableRegistryReachesCommands(t *testing.T) {
	_, am, _ := setup(t)
	put(t, am, "acme", "T1")
	other := New(t.Context(), Options{
		Auth: auth.NewManager(auth.NewStore(auth.StoreOptions{Dir: filepath.Dir(am.Store().Path()), Machines: wrongMachine{}})),
		Log:  slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	_, err := other.Reload(t.Context())
	require.Error(t, err)
	_, err = other.Login("")
	f := failure.From(err)
	assert.Equal(t, failure.Auth, f.Class)
	assert.Contains(t, f.Message, "registry cannot be read")
}

type wrongMachine struct{}

func (wrongMachine) Preferred(context.Context) (auth.MachineID, error) { return auth.MachineID{}, nil }

func (wrongMachine) Pinned(context.Context, string) (auth.MachineID, error) {
	return auth.MachineID{Source: machineID.Source, Value: "other"}, nil
}
