package store

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestListMessagesFiltersAndKeyset(t *testing.T) {
	s, sc := withChannel(t)
	write(t, s, sc, func(tx *TeamTx) error {
		for _, c := range []Conversation{
			{ID: "C2", Kind: KindChannel, Monitoring: MonitoringOn},
			{ID: "P1", Kind: KindPrivate, Archived: true},
			{ID: "D1", Kind: KindDM, Joined: true},
			{ID: "G1", Kind: KindGroupDM, Joined: true},
		} {
			if err := tx.UpsertConversation(c); err != nil {
				return err
			}
		}
		if _, err := tx.SetMonitoring("C2", MonitoringOn); err != nil {
			return err
		}
		for _, m := range []Message{
			{Conversation: "C1", TS: hts(1), User: "U1", ThreadTS: hts(1)},
			{Conversation: "C1", TS: hts(8), User: "U1", ThreadTS: hts(1), Subtype: "thread_broadcast"},
			{Conversation: "C2", TS: hts(8), User: "B1"},
			{Conversation: "P1", TS: hts(7), User: "U1"},
			{Conversation: "D1", TS: hts(6), User: "U2"},
			{Conversation: "G1", TS: hts(5), User: "U1"},
			{Conversation: "C1", TS: hts(9), User: "U1"},
		} {
			if _, err := tx.WriteMessage(m, nil, nil); err != nil {
				return err
			}
		}
		_, err := tx.DeleteMessage("C1", hts(9), "")
		return err
	})
	keys := func(f MessageFilter) []string {
		t.Helper()
		rows, err := s.ListMessages(t.Context(), "T1", f)
		require.NoError(t, err)
		out := []string{}
		for _, m := range rows {
			out = append(out, m.Conversation+"/"+m.TS)
		}
		return out
	}
	assert.Equal(t, []string{"C2/" + hts(8), "C1/" + hts(8), "P1/" + hts(7), "D1/" + hts(6), "G1/" + hts(5), "C1/" + hts(1)}, keys(MessageFilter{Limit: 100}))
	assert.Equal(t, []string{"C1/" + hts(8), "P1/" + hts(7)}, keys(MessageFilter{BeforeTS: hts(8), BeforeConversation: "C2", Limit: 2}))
	no := false
	assert.Equal(t, []string{"P1/" + hts(7)}, keys(MessageFilter{Users: []string{"U1", "B1"}, Kinds: []Kind{KindChannel, KindPrivate}, Joined: &no, Since: hts(7), Until: hts(7), Limit: 100}))
	assert.Equal(t, []string{"C1/" + hts(8)}, keys(MessageFilter{Users: []string{"U1"}, Since: hts(8), Until: hts(8), Limit: 100}), "reply selected by own timestamp and broadcast not duplicated")
	yes := true
	assert.Equal(t, []string{"D1/" + hts(6), "G1/" + hts(5)}, keys(MessageFilter{Kinds: []Kind{KindDM, KindGroupDM}, Joined: &yes, Limit: 100}))
	rows, err := s.ListMessages(t.Context(), "OTHER", MessageFilter{Limit: 100})
	require.NoError(t, err)
	assert.Empty(t, rows)
}
