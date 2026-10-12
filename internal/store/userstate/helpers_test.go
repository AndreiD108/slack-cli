package userstate

import (
	"testing"

	"github.com/AndreiD108/slack-cli/internal/store"
	"github.com/stretchr/testify/require"
)

func openTest(t *testing.T) *store.Store {
	t.Helper()
	s, err := store.Open(t.Context(), store.Options{Dir: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, s.Close()) })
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
