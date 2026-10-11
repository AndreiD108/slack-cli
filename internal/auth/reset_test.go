package auth

import (
	"crypto/rand"
	"testing"
	"time"

	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRenewalPreservesLatestConsentAndSettings(t *testing.T) {
	m := NewManager(newTestStore(t))
	first, err := m.Put(t.Context(), newLogin("acme", "T1", "U1", "xoxc-first"))
	require.NoError(t, err)
	_, _, err = m.SetSync(t.Context(), "acme", false, SyncSettings{HistoryDays: 365, UnjoinedRescan: 48 * time.Hour})
	require.NoError(t, err)
	verifier, err := NewConsentVerifier(rand.Reader, "reset-code")
	require.NoError(t, err)
	_, _, err = m.ResetConsent(t.Context(), "acme", first.Login.Generation, verifier)
	require.NoError(t, err)
	before, err := m.Load(t.Context())
	require.NoError(t, err)
	_, err = m.Put(t.Context(), newLogin("acme", "T1", "U1", "xoxc-renewed"))
	require.NoError(t, err)
	after, err := m.Load(t.Context())
	require.NoError(t, err)
	l := after.Find("acme")
	require.NoError(t, VerifyConsent(l, "reset-code"))
	assert.Equal(t, before.Find("acme").Consent, l.Consent)
	assert.Equal(t, before.Find("acme").HistoryAnchorAt, l.HistoryAnchorAt)
	assert.Equal(t, int64(365), l.HistoryDays)
	assert.Equal(t, 48*time.Hour, l.UnjoinedRescan())
	assert.False(t, l.SyncEnabled)
	assert.Equal(t, "xoxc-renewed", l.XOXC)
}

func TestResetChangesOnlyVerifierAndFencesRenewal(t *testing.T) {
	m := NewManager(newTestStore(t))
	first, err := m.Put(t.Context(), newLogin("acme", "T1", "U1", "xoxc-first"))
	require.NoError(t, err)
	_, err = m.MarkExpired(t.Context(), "acme", first.Login.Generation, "invalid_auth")
	require.NoError(t, err)
	before, err := m.Load(t.Context())
	require.NoError(t, err)
	verifier, err := NewConsentVerifier(rand.Reader, "reset-code")
	require.NoError(t, err)
	_, revision, err := m.ResetConsent(t.Context(), "acme", first.Login.Generation, verifier)
	require.NoError(t, err)
	after, err := m.Load(t.Context())
	require.NoError(t, err)
	expected := *before.Find("acme")
	expected.Consent = verifier
	assert.Equal(t, expected, *after.Find("acme"))
	assert.Equal(t, before.Active, after.Active)
	assert.Greater(t, revision, before.Revision)
	_, err = m.Put(t.Context(), newLogin("acme", "T1", "U1", "xoxc-renewed"))
	require.NoError(t, err)
	_, _, err = m.ResetConsent(t.Context(), "acme", first.Login.Generation, sharedVerifier)
	assert.Equal(t, failure.Conflict, failure.From(err).Class)
	after, err = m.Load(t.Context())
	require.NoError(t, err)
	assert.Equal(t, verifier, after.Find("acme").Consent)
}
