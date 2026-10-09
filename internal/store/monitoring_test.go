package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMonitoredCombinesSettingAndRule(t *testing.T) {
	for _, c := range []struct {
		setting Monitoring
		auto    bool
		want    bool
	}{
		{MonitoringAuto, false, false},
		{MonitoringAuto, true, true},
		{MonitoringOn, false, true},
		{MonitoringOn, true, true},
		{MonitoringOff, false, false},
		{MonitoringOff, true, false},
	} {
		conv := Conversation{Kind: KindChannel, Joined: true, Monitoring: c.setting, MonitoringAuto: c.auto}
		assert.Equal(t, c.want, conv.Monitored(), "%s auto=%v", c.setting, c.auto)
		want := TierJoined
		if c.want {
			want = TierMonitoring
		}
		assert.Equal(t, want, conv.Tier(), "%s auto=%v", c.setting, c.auto)
	}
}

func setMonitoring(t *testing.T, s *Store, sc Scope, conv string, m Monitoring) bool {
	t.Helper()
	var changed bool
	write(t, s, sc, func(tx *TeamTx) error {
		var err error
		changed, err = tx.SetMonitoring(conv, m)
		return err
	})
	return changed
}

func conversation(t *testing.T, s *Store, id string) Conversation {
	t.Helper()
	c, err := s.Conversation(t.Context(), "T1", id)
	require.NoError(t, err)
	return c
}

func TestSetMonitoringQueuesTierChangeWhenTierMoves(t *testing.T) {
	s, sc := withChannel(t)
	assert.Equal(t, MonitoringAuto, conversation(t, s, "C1").Monitoring)
	assert.True(t, setMonitoring(t, s, sc, "C1", MonitoringOn))
	assert.Equal(t, []Op{OpTier}, ops(drainAll(t, s)))
	assert.Equal(t, TierMonitoring, conversation(t, s, "C1").Tier())
	// A repeat is a no-op; off from on moves back.
	assert.False(t, setMonitoring(t, s, sc, "C1", MonitoringOn))
	assert.True(t, setMonitoring(t, s, sc, "C1", MonitoringOff))
	assert.Equal(t, []Op{OpTier}, ops(drainAll(t, s)))
	// Off to auto with the rule off: the tier stays, nothing is queued.
	assert.True(t, setMonitoring(t, s, sc, "C1", MonitoringAuto))
	assert.Empty(t, drainAll(t, s))
	// An unknown setting or conversation is refused.
	err := s.WriteTeam(t.Context(), sc, func(tx *TeamTx) error {
		_, err := tx.SetMonitoring("C1", Monitoring("maybe"))
		return err
	})
	require.ErrorContains(t, err, "not auto, on, or off")
	err = s.WriteTeam(t.Context(), sc, func(tx *TeamTx) error {
		_, err := tx.SetMonitoring("C9", MonitoringOn)
		return err
	})
	assert.ErrorIs(t, err, ErrNotFound)
}

func TestSetMonitoringAutoMovesOnlyUnderAuto(t *testing.T) {
	s, sc := withChannel(t)
	setAuto := func(on bool) bool {
		var moved bool
		require.NoError(t, s.Write(t.Context(), func(tx *Tx) error {
			var err error
			moved, err = tx.SetMonitoringAuto("T1", "C1", on)
			return err
		}))
		return moved
	}
	assert.True(t, setAuto(true))
	assert.False(t, setAuto(true), "repeat")
	c := conversation(t, s, "C1")
	assert.True(t, c.MonitoringAuto)
	assert.Equal(t, TierMonitoring, c.Tier())
	// Under an override the flag is recorded but the tier does not move.
	setMonitoring(t, s, sc, "C1", MonitoringOff)
	drainAll(t, s)
	assert.False(t, setAuto(false))
	assert.False(t, conversation(t, s, "C1").MonitoringAuto)
	assert.False(t, setAuto(true))
	// Membership flips keep the monitoring tier.
	setMonitoring(t, s, sc, "C1", MonitoringAuto)
	drainAll(t, s)
	assert.True(t, setMembership(t, s, sc, "C1", false))
	assert.Empty(t, ops(drainAll(t, s)), "leaving a monitoring channel moves no tier")
	assert.Equal(t, TierMonitoring, conversation(t, s, "C1").Tier())
}

func TestBotPostsCountsUndeletedBotPosts(t *testing.T) {
	s, sc := withChannel(t)
	upsert(t, s, sc, Message{Conversation: "C1", TS: "1.1", User: "B1", Text: "", BotPost: true})
	upsert(t, s, sc, Message{Conversation: "C1", TS: "1.2", User: "B1", Text: "x", BotPost: true})
	upsert(t, s, sc, Message{Conversation: "C1", TS: "1.3", User: "U1", Text: "hi"})
	assert.True(t, getMessage(t, s, "1.1").BotPost)
	assert.False(t, getMessage(t, s, "1.3").BotPost)
	counts := func() (int, int) {
		var messages, bots int
		require.NoError(t, s.Write(t.Context(), func(tx *Tx) error {
			var err error
			messages, bots, err = tx.BotPosts("T1", "C1")
			return err
		}))
		return messages, bots
	}
	messages, bots := counts()
	assert.Equal(t, [2]int{3, 2}, [2]int{messages, bots})
	write(t, s, sc, func(tx *TeamTx) error {
		_, err := tx.DeleteMessage("C1", "1.2", "")
		return err
	})
	messages, bots = counts()
	assert.Equal(t, [2]int{2, 1}, [2]int{messages, bots})
}

// TestBotPostBackfillFollowsAttachmentKinds runs migrations up to 0008,
// stores raw messages of every attachment kind, then applies 0009.
func TestBotPostBackfillFollowsAttachmentKinds(t *testing.T) {
	db, err := openDB(filepath.Join(t.TempDir(), "m.db"), 1, "foreign_keys(1)")
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	ctx := t.Context()
	require.NoError(t, migrate(ctx, db, migrations[:8], nil))
	_, err = db.ExecContext(ctx, `INSERT INTO workspaces (team_id, host, updated_at) VALUES ('T1', 'w', 0);
		INSERT INTO conversations (team_id, id, kind, name, updated_at) VALUES ('T1', 'C1', 'channel', 'c', 0)`)
	require.NoError(t, err)
	fixtures, err := os.ReadFile(filepath.Join("..", "fakeslack", "testdata", "attachments.json"))
	require.NoError(t, err)
	var cards []json.RawMessage
	require.NoError(t, json.Unmarshal(fixtures, &cards))
	rows := []struct {
		ts   string
		raw  string
		want int
	}{
		{"1.1", `{"bot_id":"B1","text":"","attachments":[` + string(cards[0]) + `]}`, 1}, // card
		{"1.2", `{"subtype":"bot_message","text":"plain alert"}`, 1},                     // text only
		{"1.3", `{"user":"U1","text":"hello"}`, 0},                                       // human
		{"1.4", `{"bot_id":"B1","attachments":[` + string(cards[5]) + `]}`, 0},           // link
		{"1.5", `{"bot_id":"B1","attachments":[` + string(cards[6]) + `]}`, 0},           // quote
		{"1.6", `{"bot_id":"B1","attachments":[` + string(cards[7]) + `]}`, 0},           // app
		{"1.7", `{"bot_id":"B1","attachments":[` + string(cards[8]) + `]}`, 1},           // image-only card
		{"1.8", `{"user":"U1","attachments":[` + string(cards[0]) + `]}`, 0},             // a human's card
	}
	for _, r := range rows {
		_, err := db.ExecContext(ctx, `INSERT INTO messages (team_id, conversation_id, ts, user_id, subtype, text, raw, revision, updated_at)
			VALUES ('T1', 'C1', ?, 'X', json_extract(?2, '$.subtype'), COALESCE(json_extract(?2, '$.text'), ''), ?2, 1, 0)`, r.ts, r.raw)
		require.NoError(t, err)
	}
	require.NoError(t, migrate(ctx, db, migrations, nil))
	for _, r := range rows {
		var got int
		require.NoError(t, db.QueryRowContext(ctx, "SELECT bot_post FROM messages WHERE ts = ?", r.ts).Scan(&got))
		assert.Equal(t, r.want, got, "ts %s", r.ts)
	}
	var version int
	require.NoError(t, db.QueryRowContext(ctx, "SELECT COUNT(*) FROM chunker_versions").Scan(&version))
	assert.Equal(t, 0, version, "chunks rebuild on the next start")
}
