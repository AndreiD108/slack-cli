package store

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func hts(i int) string { return fmt.Sprintf("1700000000.%06d", i) }

// withThreads stores top-level 1..4 and 9, a thread on 1 with reply 5, and a
// thread on 6 with reply 7 and deleted reply 8.
func withThreads(t *testing.T) *Store {
	t.Helper()
	s, sc := withChannel(t)
	for _, m := range []Message{
		{TS: hts(1), ThreadTS: hts(1), ReplyCount: 1},
		{TS: hts(2)},
		{TS: hts(3)},
		{TS: hts(4)},
		{TS: hts(5), ThreadTS: hts(1)},
		{TS: hts(6), ThreadTS: hts(6), ReplyCount: 1},
		{TS: hts(7), ThreadTS: hts(6)},
		{TS: hts(8), ThreadTS: hts(6)},
		{TS: hts(9)},
	} {
		m.Conversation, m.User, m.Text = "C1", "U1", "m"
		upsert(t, s, sc, m)
	}
	write(t, s, sc, func(tx *TeamTx) error { _, err := tx.DeleteMessage("C1", hts(8), ""); return err })
	return s
}

func tsOf(ms []Message) []string {
	out := make([]string, len(ms))
	for i, m := range ms {
		out[i] = m.TS
	}
	return out
}

func TestHistoryRepliesSelectsRepliesByTheirOwnTS(t *testing.T) {
	s := withThreads(t)
	window := HistoryFilter{Since: hts(4), Until: hts(8), Limit: 10}
	plain, err := s.History(t.Context(), "T1", "C1", window)
	require.NoError(t, err)
	assert.Equal(t, []string{hts(6), hts(4)}, tsOf(plain), "top level only")

	window.Replies = true
	all, err := s.History(t.Context(), "T1", "C1", window)
	require.NoError(t, err)
	assert.Equal(t, []string{hts(7), hts(6), hts(5), hts(4)}, tsOf(all),
		"reply 5 under the older parent 1 is in by its own ts; the tombstone 8 is out")
}

func TestAroundWalksTheAnchorsContainer(t *testing.T) {
	s := withThreads(t)
	around := func(ts, thread string, before, after int) ([]string, []string) {
		t.Helper()
		older, newer, err := s.Around(t.Context(), "T1", "C1", ts, thread, before, after)
		require.NoError(t, err)
		return tsOf(older), tsOf(newer)
	}

	older, newer := around(hts(5), hts(1), 5, 5)
	assert.Equal(t, []string{hts(1)}, older, "a reply's older side is its thread: the parent")
	assert.Empty(t, newer, "nothing newer in the thread")

	older, newer = around(hts(6), "", 2, 5)
	assert.Equal(t, []string{hts(3), hts(4)}, older, "nearest two, oldest first; reply 5 is not top level")
	assert.Equal(t, []string{hts(9)}, newer, "replies 7 and 8 stay in their thread")

	older, newer = around(hts(6), hts(6), 5, 5)
	assert.Empty(t, older)
	assert.Equal(t, []string{hts(7)}, newer, "the tombstone is left out")

	older, newer = around(hts(2), "", 0, 1)
	assert.Empty(t, older, "before 0 asks for nothing")
	assert.Equal(t, []string{hts(3)}, newer)
}
