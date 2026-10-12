package attempts

import (
	"encoding/json"
	"testing"

	"github.com/AndreiD108/slack-cli/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func reserve(t *testing.T, s *store.Store, sc store.Scope, a Attempt) (Attempt, bool) {
	t.Helper()
	var got Attempt
	var created bool
	write(t, s, sc, func(tx *store.TeamTx) error {
		var err error
		got, created, err = ReserveAttempt(tx, a)
		return err
	})
	return got, created
}

func move(s *store.Store, t *testing.T, id string, state AttemptState, slack, outcome string) error {
	var sl, out json.RawMessage
	if slack != "" {
		sl = json.RawMessage(slack)
	}
	if outcome != "" {
		out = json.RawMessage(outcome)
	}
	return s.Write(t.Context(), func(tx *store.Tx) error { return MoveAttempt(tx, id, state, sl, out) })
}

func TestReserveAttemptReturnsTheStoredRowForAKnownID(t *testing.T) {
	s := openTest(t)
	sc := bind(t, s, "T1", 1)
	first, created := reserve(t, s, sc, Attempt{ID: "attempt-1", Login: "a", Operation: "message.send", Target: json.RawMessage(`{"conversation":"C1"}`)})
	require.True(t, created)
	assert.Equal(t, AttemptReserved, first.State)
	assert.Equal(t, "T1", first.TeamID)

	again, created := reserve(t, s, sc, Attempt{ID: "attempt-1", Login: "b", Operation: "reaction.add", Target: json.RawMessage(`{}`)})
	assert.False(t, created)
	assert.Equal(t, "a", again.Login, "the first reservation is kept")
	assert.Equal(t, "message.send", again.Operation)
	assert.JSONEq(t, `{"conversation":"C1"}`, string(again.Target))
	assert.Equal(t, 1, count(t, s, `SELECT count(*) FROM attempts`))
}

func TestReserveAttemptUnderAReplacedSessionWritesNothing(t *testing.T) {
	s := openTest(t)
	old := bind(t, s, "T1", 1)
	bind(t, s, "T1", 2)
	err := s.WriteTeam(t.Context(), old, func(tx *store.TeamTx) error {
		_, _, err := ReserveAttempt(tx, Attempt{ID: "attempt-1", Login: "a", Operation: "message.send", Target: json.RawMessage(`{}`)})
		return err
	})
	require.ErrorIs(t, err, store.ErrStaleGeneration)
	assert.Equal(t, 0, count(t, s, `SELECT count(*) FROM attempts`))
}

func TestMoveAttemptFollowsTheStateOrder(t *testing.T) {
	s := openTest(t)
	sc := bind(t, s, "T1", 1)
	reserve(t, s, sc, Attempt{ID: "attempt-1", Login: "a", Operation: "message.send", Target: json.RawMessage(`{}`)})

	require.Error(t, move(s, t, "attempt-1", AttemptConfirmed, "", ""), "reserved cannot skip sent")
	require.NoError(t, move(s, t, "attempt-1", AttemptSent, `{"ok":true,"ts":"1"}`, ""))
	require.NoError(t, move(s, t, "attempt-1", AttemptConfirmed, "", `{"ts":"1"}`))
	require.Error(t, move(s, t, "attempt-1", AttemptUncertain, "", ""), "a final state never moves")
	require.ErrorIs(t, move(s, t, "missing-1", AttemptSent, "", ""), store.ErrNotFound)

	a, err := Get(s, t.Context(), "attempt-1")
	require.NoError(t, err)
	assert.Equal(t, AttemptConfirmed, a.State)
	assert.JSONEq(t, `{"ok":true,"ts":"1"}`, string(a.Slack), "a later move without a summary keeps it")
	assert.JSONEq(t, `{"ts":"1"}`, string(a.Outcome))
	_, err = Get(s, t.Context(), "missing-1")
	require.ErrorIs(t, err, store.ErrNotFound)
}

func TestAttemptSnapshotIsImmutableAndSurvivesReopen(t *testing.T) {
	dir := t.TempDir()
	s := openAt(t, dir)
	sc := bind(t, s, "T1", 1)
	reserve(t, s, sc, Attempt{ID: "snapshot-1", Login: "a", Operation: "drafts.schedule", Target: json.RawMessage(`{"id":"Dr1","at":1900000000}`)})
	snapshot := json.RawMessage(`{"id":"Dr1","last_updated_ts":"1800000000.000001","file_ids":["F1"]}`)
	require.NoError(t, s.Write(t.Context(), func(tx *store.Tx) error { return SetAttemptSnapshot(tx, "snapshot-1", snapshot) }))
	require.Error(t, s.Write(t.Context(), func(tx *store.Tx) error { return SetAttemptSnapshot(tx, "snapshot-1", json.RawMessage(`{}`)) }))
	require.NoError(t, move(s, t, "snapshot-1", AttemptSent, `{"ok":true}`, ""))
	require.Error(t, s.Write(t.Context(), func(tx *store.Tx) error { return SetAttemptSnapshot(tx, "snapshot-1", snapshot) }))
	require.NoError(t, s.Close())
	s = openAt(t, dir)
	a, err := Get(s, t.Context(), "snapshot-1")
	require.NoError(t, err)
	assert.JSONEq(t, string(snapshot), string(a.Snapshot))
}

func TestUncertainOpenAttemptsSurvivesReopen(t *testing.T) {
	dir := t.TempDir()
	s := openAt(t, dir)
	sc := bind(t, s, "T1", 1)
	for _, id := range []string{"reserved-1", "sent-0001", "confirmed-1", "failed-01"} {
		reserve(t, s, sc, Attempt{ID: id, Login: "a", Operation: "message.send", Target: json.RawMessage(`{}`)})
	}
	require.NoError(t, move(s, t, "sent-0001", AttemptSent, `{"ok":true}`, ""))
	require.NoError(t, move(s, t, "confirmed-1", AttemptSent, `{"ok":true}`, ""))
	require.NoError(t, move(s, t, "confirmed-1", AttemptConfirmed, "", `{}`))
	require.NoError(t, move(s, t, "failed-01", AttemptFailed, "", `{}`))
	require.NoError(t, s.Close())

	s = openAt(t, dir)
	var n int64
	require.NoError(t, s.Write(t.Context(), func(tx *store.Tx) error {
		var err error
		n, err = UncertainOpenAttempts(tx)
		return err
	}))
	assert.EqualValues(t, 2, n)
	for id, want := range map[string]AttemptState{
		"reserved-1": AttemptUncertain, "sent-0001": AttemptUncertain, "confirmed-1": AttemptConfirmed, "failed-01": AttemptFailed,
	} {
		a, err := Get(s, t.Context(), id)
		require.NoError(t, err)
		assert.Equal(t, want, a.State, id)
	}
}

func openTest(t *testing.T) *store.Store {
	t.Helper()
	return openAt(t, t.TempDir())
}

func openAt(t *testing.T, dir string) *store.Store {
	t.Helper()
	s, err := store.Open(t.Context(), store.Options{Dir: dir})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func bind(t *testing.T, s *store.Store, team string, generation uint64) store.Scope {
	t.Helper()
	require.NoError(t, s.Bind(t.Context(), store.Binding{TeamID: team, Host: "test.slack.com", Login: "l-" + team, UserID: "U1", Generation: generation}))
	return store.Scope{TeamID: team, Generation: generation}
}

func write(t *testing.T, s *store.Store, scope store.Scope, fn func(*store.TeamTx) error) {
	t.Helper()
	require.NoError(t, s.WriteTeam(t.Context(), scope, fn))
}

func count(t *testing.T, s *store.Store, query string) int {
	t.Helper()
	var n int
	require.NoError(t, s.Reader().QueryRowContext(t.Context(), query).Scan(&n))
	return n
}
