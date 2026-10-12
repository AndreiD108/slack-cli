package search

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/search/vector"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// addAlerts adds the joined channel C3 alerts and, when override is set,
// pins its monitoring setting.
func (f *fixture) addAlerts(override store.Monitoring) {
	f.t.Helper()
	f.write(func(tx *store.TeamTx) error {
		if err := tx.UpsertConversation(store.Conversation{ID: "C3", Kind: store.KindChannel, Name: "alerts", Joined: true}); err != nil {
			return err
		}
		if override != "" {
			if _, err := tx.SetMonitoring("C3", override); err != nil {
				return err
			}
		}
		_, err := tx.SQL().ExecContext(tx.Context(), "UPDATE coverage SET state = 'current', history_exhausted = 1 WHERE team_id = ?", team)
		return err
	})
}

func TestSearchMonitoringTier(t *testing.T) {
	f := newFixture(t)
	f.addAlerts(store.MonitoringOn)
	f.add(post("C1", at(0, 10), "U1", long("disk full")), post("C3", at(0, 20), "U2", long("disk full")),
		post("C2", at(0, 30), "U2", long("disk full")))
	f.drain()

	r := f.search(wire.SearchQuery{Query: "disk"})
	assert.Equal(t, []string{"C1"}, convIDs(r), "default scope leaves the monitoring tier out")
	assert.Equal(t, []string{wire.TierJoined}, r.Tiers)

	r = f.search(wire.SearchQuery{Query: "disk", Monitoring: true})
	assert.Equal(t, []string{"C3"}, convIDs(r), "--monitoring searches the monitoring tier alone")
	assert.Equal(t, []string{wire.TierMonitoring}, r.Tiers)
	assert.Equal(t, wire.SearchOK, r.Status)

	r = f.search(wire.SearchQuery{Query: "disk", Channels: []string{"#alerts"}})
	assert.Equal(t, []string{"C3"}, convIDs(r), "a named monitoring channel is searched without the flag")
	assert.Equal(t, []string{wire.TierJoined, wire.TierMonitoring}, r.Tiers)

	r = f.search(wire.SearchQuery{Query: "disk", IncludeUnjoined: true})
	assert.ElementsMatch(t, []string{"C1", "C2"}, convIDs(r), "--include-unjoined does not add monitoring")
	assert.Equal(t, []string{wire.TierJoined, wire.TierUnjoined}, r.Tiers)

	for name, q := range map[string]wire.SearchQuery{
		"with include-unjoined":          {Query: "disk", Monitoring: true, IncludeUnjoined: true},
		"naming a joined channel":        {Query: "disk", Monitoring: true, Channels: []string{"#general"}},
		"naming an unjoined channel too": {Query: "disk", Monitoring: true, Channels: []string{"#alerts", "#random"}},
	} {
		_, err := f.s.Search(t.Context(), f.sc, q)
		var fe *failure.Error
		require.ErrorAs(t, err, &fe, name)
		assert.Equal(t, failure.Usage, fe.Class, name)
	}
}

func TestSearchMonitoringAutoAndOff(t *testing.T) {
	f := newFixture(t)
	f.addAlerts("")
	msgs := make([]store.Message, 0, 100)
	for i := range 100 {
		m := post("C3", at(i/60, i%60), "B1", long("pager fired", "alert"))
		m.BotPost = true
		msgs = append(msgs, m)
	}
	f.add(msgs...)
	f.drain()

	assert.Empty(t, f.search(wire.SearchQuery{Query: "pager"}).Results, "a channel of bot posts classifies monitoring on index")
	r := f.search(wire.SearchQuery{Query: "pager", Monitoring: true})
	assert.Equal(t, []string{"C3"}, convIDs(r))

	f.write(func(tx *store.TeamTx) error {
		_, err := tx.SetMonitoring("C3", store.MonitoringOff)
		return err
	})
	f.drain()
	assert.Equal(t, []string{"C3"}, convIDs(f.search(wire.SearchQuery{Query: "pager"})), "off moves the chunks back to the joined tier")
	assert.Empty(t, f.search(wire.SearchQuery{Query: "pager", Monitoring: true}).Results)
}

// recordingDense records the tiers each dense call asked for and answers
// with fixed hits: vector rows as they may lag behind the chunk table.
type recordingDense struct {
	tiers [][]string
	hits  []vector.Hit
}

func (d *recordingDense) Dense(_ context.Context, q vector.Query) (vector.Result, error) {
	d.tiers = append(d.tiers, q.Tiers)
	return vector.Result{Hits: d.hits}, nil
}

func TestSearchDropsStaleVectorsOfMonitoringChunks(t *testing.T) {
	f := newFixture(t)
	f.addAlerts("")
	f.add(post("C1", at(0, 10), "U1", long("disk full")), post("C3", at(0, 20), "U2", long("rack on fire")))
	f.drain()
	var id int64
	var hash string
	require.NoError(t, f.st.Reader().QueryRow("SELECT id, hash FROM chunks WHERE conversation_id = 'C3'").Scan(&id, &hash))
	dense := &recordingDense{hits: []vector.Hit{{ChunkID: id, Hash: hash}}}
	f.s.Dense = dense
	assert.ElementsMatch(t, []string{"C1", "C3"}, convIDs(f.search(wire.SearchQuery{Query: "disk"})), "the vector hit joins the results")

	f.write(func(tx *store.TeamTx) error {
		_, err := tx.SetMonitoring("C3", store.MonitoringOn)
		return err
	})
	f.drain()
	assert.Equal(t, []string{"C1"}, convIDs(f.search(wire.SearchQuery{Query: "disk", Channels: []string{"#general", "#alerts"}})),
		"a vector not yet deleted does not surface a chunk now in the monitoring tier")
}

func TestSearchMonitoringSkipsDense(t *testing.T) {
	f := newFixture(t)
	f.addAlerts(store.MonitoringOn)
	dense := &recordingDense{}
	f.s.Dense = dense
	f.add(post("C1", at(0, 10), "U1", long("disk full")), post("C3", at(0, 20), "U2", long("disk full")))
	f.drain()

	f.search(wire.SearchQuery{Query: "disk", Monitoring: true})
	assert.Empty(t, dense.tiers, "the monitoring tier has no vectors: the dense leg is skipped")

	f.search(wire.SearchQuery{Query: "disk"})
	require.Len(t, dense.tiers, 1)
	assert.Equal(t, []string{wire.TierJoined}, dense.tiers[0])

	f.search(wire.SearchQuery{Query: "disk", Channels: []string{"#alerts", "#general"}})
	require.Len(t, dense.tiers, 2)
	assert.Equal(t, []string{wire.TierJoined}, dense.tiers[1], "the dense leg asks only for tiers that hold vectors")
}
