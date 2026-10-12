package userstate

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/AndreiD108/slack-cli/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDraftReplayCannotResurrectAnIDMissingFromCompleteSnapshot(t *testing.T) {
	s := openTest(t)
	scope := bind(t, s, "T1", 1)
	observed := time.Now().Add(-time.Hour)
	snapshot := observed.Add(time.Minute)
	write(t, s, scope, func(tx *store.TeamTx) error { return ReplaceDrafts(tx, "U1", nil, snapshot) })
	old := Draft{ID: "DrMissing", UserID: "U1", Version: "1700000000.000001", ObservedAt: observed, Present: true, Raw: json.RawMessage(`{"blocks":[]}`)}
	write(t, s, scope, func(tx *store.TeamTx) error { return UpsertDraft(tx, old) })
	_, err := GetDraft(s, t.Context(), "T1", "U1", old.ID)
	require.ErrorIs(t, err, store.ErrNotFound)
	rows, err := Drafts(s, t.Context(), "T1", "U1", "", "", 10)
	require.NoError(t, err)
	assert.Empty(t, rows)

	newer := old
	newer.ObservedAt = snapshot.Add(time.Second)
	newer.Version = "1700000000.000002"
	write(t, s, scope, func(tx *store.TeamTx) error { return UpsertDraft(tx, newer) })
	got, err := GetDraft(s, t.Context(), "T1", "U1", newer.ID)
	require.NoError(t, err)
	assert.True(t, got.Present)
	assert.Equal(t, newer.Version, got.Version)
}

func TestDraftSnapshotFenceIsScopedToUser(t *testing.T) {
	s := openTest(t)
	scope := bind(t, s, "T1", 1)
	observed := time.Now().Add(-time.Hour)
	write(t, s, scope, func(tx *store.TeamTx) error { return ReplaceDrafts(tx, "U1", nil, observed.Add(time.Minute)) })
	other := Draft{ID: "DrOther", UserID: "U2", Version: "1700000000.000001", ObservedAt: observed, Present: true}
	write(t, s, scope, func(tx *store.TeamTx) error { return UpsertDraft(tx, other) })
	got, err := GetDraft(s, t.Context(), "T1", "U2", other.ID)
	require.NoError(t, err)
	assert.True(t, got.Present)
}
