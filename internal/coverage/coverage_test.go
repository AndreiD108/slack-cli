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
