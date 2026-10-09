package store

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/coverage"
)

func TestTierOf(t *testing.T) {
	for _, c := range []struct {
		kind   Kind
		joined bool
		want   Tier
	}{
		{KindChannel, true, TierJoined},
		{KindChannel, false, TierUnjoined},
		{KindPrivate, true, TierJoined},
		{KindPrivate, false, TierJoined},
		{KindDM, true, TierJoined},
		{KindDM, false, TierJoined},
		{KindGroupDM, true, TierJoined},
		{KindGroupDM, false, TierJoined},
	} {
		assert.Equal(t, c.want, TierOf(c.kind, c.joined, false), "%s joined=%v", c.kind, c.joined)
		assert.Equal(t, TierMonitoring, TierOf(c.kind, c.joined, true), "%s joined=%v monitoring", c.kind, c.joined)
	}
}

func setMembership(t *testing.T, s *Store, sc Scope, conv string, joined bool) bool {
	t.Helper()
	var changed bool
	write(t, s, sc, func(tx *TeamTx) error {
		var err error
		changed, err = tx.SetMembership(conv, joined)
		return err
	})
	return changed
}

func coverageOf(t *testing.T, s *Store, conv string) coverage.Row {
	t.Helper()
	row, ok, err := coverage.Get(t.Context(), s.Reader(), "T1", conv)
	require.NoError(t, err)
	require.True(t, ok, "coverage row for %s", conv)
	return row
}

func TestNewConversationCoverage(t *testing.T) {
	s := openTest(t)
	sc := bind(t, s, "T1", 1)
	write(t, s, sc, func(tx *TeamTx) error {
		if err := tx.UpsertConversation(Conversation{ID: "C1", Kind: KindChannel, Joined: true}); err != nil {
			return err
		}
		return tx.UpsertConversation(Conversation{ID: "C2", Kind: KindChannel})
	})
	assert.Equal(t, coverage.Hydrating, coverageOf(t, s, "C1").State)
	assert.Equal(t, coverage.Stale, coverageOf(t, s, "C2").State)
	c, err := s.Conversation(t.Context(), "T1", "C1")
	require.NoError(t, err)
	assert.True(t, c.Joined)
}

func TestSetMembershipRepeatIsNoop(t *testing.T) {
	s, sc := withChannel(t)
	before := coverageOf(t, s, "C1")
	assert.False(t, setMembership(t, s, sc, "C1", true))
	assert.Equal(t, before, coverageOf(t, s, "C1"))
	assert.Empty(t, drainAll(t, s))
	// A re-upsert carrying the same membership is also no flip.
	write(t, s, sc, func(tx *TeamTx) error {
		return tx.UpsertConversation(Conversation{ID: "C1", Kind: KindChannel, Name: "renamed", Joined: true})
	})
	assert.Empty(t, drainAll(t, s))
}

func TestSetMembershipOutcomes(t *testing.T) {
	s := openTest(t)
	sc := bind(t, s, "T1", 1)
	write(t, s, sc, func(tx *TeamTx) error {
		for _, c := range []Conversation{
			{ID: "CPUB", Kind: KindChannel, Joined: true},
			{ID: "GPRIV", Kind: KindPrivate, Joined: true},
			{ID: "GMPIM", Kind: KindGroupDM, Joined: true},
		} {
			if err := tx.UpsertConversation(c); err != nil {
				return err
			}
		}
		return nil
	})
	drainAll(t, s)

	// Leaving a public channel: stale, tier moves to unjoined.
	assert.True(t, setMembership(t, s, sc, "CPUB", false))
	assert.Equal(t, coverage.Stale, coverageOf(t, s, "CPUB").State)
	changes := drainAll(t, s)
	require.Len(t, changes, 1)
	assert.Equal(t, OpTier, changes[0].Op)
	assert.Equal(t, "CPUB", changes[0].ConversationID)

	// Leaving a private channel or group DM: partial/left_private, tier stays joined.
	for _, id := range []string{"GPRIV", "GMPIM"} {
		assert.True(t, setMembership(t, s, sc, id, false))
		row := coverageOf(t, s, id)
		assert.Equal(t, coverage.Partial, row.State, id)
		assert.Equal(t, coverage.ReasonLeftPrivate, row.Reason, id)
	}
	assert.Empty(t, drainAll(t, s), "no tier change for private conversations")

	// Joining: hydrating, reason cleared, tier change for the public channel only.
	assert.True(t, setMembership(t, s, sc, "CPUB", true))
	assert.True(t, setMembership(t, s, sc, "GPRIV", true))
	assert.Equal(t, coverage.Hydrating, coverageOf(t, s, "CPUB").State)
	row := coverageOf(t, s, "GPRIV")
	assert.Equal(t, coverage.Hydrating, row.State)
	assert.Empty(t, row.Reason)
	changes = drainAll(t, s)
	require.Len(t, changes, 1)
	assert.Equal(t, "CPUB", changes[0].ConversationID)
}

func TestSetMembershipUnknownConversation(t *testing.T) {
	s := openTest(t)
	sc := bind(t, s, "T1", 1)
	err := s.WriteTeam(t.Context(), sc, func(tx *TeamTx) error {
		_, err := tx.SetMembership("CX", true)
		return err
	})
	assert.ErrorIs(t, err, ErrNotFound)
}

func TestKindChangeMovingTierQueuesTierChange(t *testing.T) {
	s := openTest(t)
	sc := bind(t, s, "T1", 1)
	write(t, s, sc, func(tx *TeamTx) error {
		return tx.UpsertConversation(Conversation{ID: "C1", Kind: KindChannel})
	})
	drainAll(t, s)
	// An unjoined public channel converted to private is in the joined tier.
	write(t, s, sc, func(tx *TeamTx) error {
		return tx.UpsertConversation(Conversation{ID: "C1", Kind: KindPrivate})
	})
	assert.Equal(t, []Op{OpTier}, ops(drainAll(t, s)))
}
