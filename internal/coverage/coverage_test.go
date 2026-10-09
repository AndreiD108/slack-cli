package coverage_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/coverage"
	"github.com/AndreiD108/slack-cli/internal/store"
)

func TestGapsAndMissingRow(t *testing.T) {
	s, err := store.Open(t.Context(), store.Options{Dir: t.TempDir()})
	require.NoError(t, err)
	defer func() { _ = s.Close() }()
	require.NoError(t, s.Bind(t.Context(), store.Binding{TeamID: "T1", Host: "h", Login: "l", UserID: "U1", Generation: 1}))

	_, ok, err := coverage.Get(t.Context(), s.Reader(), "T1", "C1")
	require.NoError(t, err)
	assert.False(t, ok)

	now := time.UnixMilli(1_700_000_000_000)
	var id int64
	require.NoError(t, s.Write(t.Context(), func(tx *store.Tx) error {
		var err error
		if id, err = coverage.OpenGap(tx.Context(), tx.SQL(), "T1", "feed", "reconnect", "", now); err != nil {
			return err
		}
		if err := coverage.CloseGap(tx.Context(), tx.SQL(), id, now.Add(time.Minute)); err != nil {
			return err
		}
		return coverage.CloseGap(tx.Context(), tx.SQL(), id, now.Add(time.Hour))
	}))
	var closed int64
	require.NoError(t, s.Reader().QueryRowContext(t.Context(), "SELECT closed_at FROM gaps WHERE id = ?", id).Scan(&closed))
	assert.Equal(t, now.Add(time.Minute).UnixMilli(), closed, "the first close time stays")
}

func TestCapAndReopen(t *testing.T) {
	s, err := store.Open(t.Context(), store.Options{Dir: t.TempDir()})
	require.NoError(t, err)
	defer func() { _ = s.Close() }()
	require.NoError(t, s.Bind(t.Context(), store.Binding{TeamID: "T1", Host: "h", Login: "l", UserID: "U1", Generation: 1}))
	now := time.UnixMilli(1_700_000_000_000)
	write := func(fn func(tx *store.Tx) error) {
		t.Helper()
		require.NoError(t, s.Write(t.Context(), fn))
	}
	write(func(tx *store.Tx) error {
		if _, err := tx.SQL().ExecContext(tx.Context(), `INSERT INTO conversations (team_id, id, kind, joined, raw, updated_at)
			VALUES ('T1', 'C1', 'channel', 1, '{}', 0)`); err != nil {
			return err
		}
		if err := coverage.Ensure(tx.Context(), tx.SQL(), "T1", "C1", coverage.Stale, now); err != nil {
			return err
		}
		if err := coverage.Reach(tx.Context(), tx.SQL(), "T1", "C1", "200.000000", now); err != nil {
			return err
		}
		return coverage.Cap(tx.Context(), tx.SQL(), "T1", "C1", "100.000000", now)
	})
	row, _, err := coverage.Get(t.Context(), s.Reader(), "T1", "C1")
	require.NoError(t, err)
	assert.Equal(t, coverage.Stale, row.State, "a cap is not a partial state")
	assert.True(t, row.HistoryExhausted)
	assert.True(t, row.HistoryCapped)
	assert.Equal(t, "100.000000", row.OldestTS, "coverage reaches the floor")

	write(func(tx *store.Tx) error { return coverage.Reopen(tx.Context(), tx.SQL(), "T1", "C1", now) })
	row, _, err = coverage.Get(t.Context(), s.Reader(), "T1", "C1")
	require.NoError(t, err)
	assert.False(t, row.HistoryExhausted)
	assert.False(t, row.HistoryCapped)
	assert.Equal(t, "100.000000", row.OldestTS, "the pass resumes from the floor")

	write(func(tx *store.Tx) error {
		if err := coverage.Exhaust(tx.Context(), tx.SQL(), "T1", "C1", "", now); err != nil {
			return err
		}
		return coverage.Reopen(tx.Context(), tx.SQL(), "T1", "C1", now)
	})
	row, _, err = coverage.Get(t.Context(), s.Reader(), "T1", "C1")
	require.NoError(t, err)
	assert.True(t, row.HistoryExhausted, "Reopen touches only capped rows")
	assert.False(t, row.HistoryCapped)

	listed, err := coverage.List(t.Context(), s.Reader(), "T1")
	require.NoError(t, err)
	require.Len(t, listed, 1)
	assert.True(t, listed[0].HistoryExhausted)
}
