package store

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func noteLatestReply(t *testing.T, s *Store, sc Scope, parent, reply string) bool {
	t.Helper()
	var moved bool
	write(t, s, sc, func(tx *TeamTx) error {
		var err error
		moved, err = tx.NoteLatestReply("C1", parent, reply)
		return err
	})
	return moved
}

func repairThreadState(t *testing.T, s *Store, sc Scope, parent string, count int, latest string) bool {
	t.Helper()
	var moved bool
	write(t, s, sc, func(tx *TeamTx) error {
		var err error
		moved, err = tx.RepairThreadState("C1", parent, count, latest)
		return err
	})
	return moved
}

func fetchedMark(t *testing.T, s *Store, parent string) string {
	t.Helper()
	mark, _, err := s.Checkpoint(t.Context(), "T1", "C1", RepliesCheckpoint(parent))
	require.NoError(t, err)
	return mark
}

// fetchedThread stores a parent with one fetched reply, the thread complete.
func fetchedThread(t *testing.T) (*Store, Scope) {
	t.Helper()
	s, sc := withChannel(t)
	upsert(t, s, sc, Message{Conversation: "C1", TS: "100.1", Text: "parent", ThreadTS: "100.1", ReplyCount: 1, LatestReply: "101.1"})
	upsert(t, s, sc, Message{Conversation: "C1", TS: "101.1", Text: "reply", ThreadTS: "100.1"})
	write(t, s, sc, func(tx *TeamTx) error { return tx.SetCheckpoint("C1", RepliesCheckpoint("100.1"), "101.1") })
	targets, err := s.ThreadTargets(t.Context(), "T1", "C1", "", 10)
	require.NoError(t, err)
	require.Empty(t, targets, "every reply fetched")
	return s, sc
}

func TestNoteLatestReplyRaisesThreadTarget(t *testing.T) {
	s, sc := fetchedThread(t)

	assert.False(t, noteLatestReply(t, s, sc, "100.1", "101.1"), "the reply is stored")
	assert.False(t, noteLatestReply(t, s, sc, "C1", "999.1"), "no such parent")

	assert.True(t, noteLatestReply(t, s, sc, "100.1", "102.1"))
	p := getMessage(t, s, "100.1")
	assert.Equal(t, "102.1", p.LatestReply)
	assert.Equal(t, 2, p.ReplyCount, "the stored reply plus the noted one")
	targets, err := s.ThreadTargets(t.Context(), "T1", "C1", "", 10)
	require.NoError(t, err)
	require.Len(t, targets, 1)
	assert.Equal(t, ThreadTarget{TS: "100.1", LatestReply: "102.1", Fetched: "101.1"}, targets[0])

	assert.False(t, noteLatestReply(t, s, sc, "100.1", "102.1"), "noted twice moves nothing")
	assert.False(t, noteLatestReply(t, s, sc, "100.1", "101.5"), "a pending fetch from the mark covers it")
	assert.True(t, noteLatestReply(t, s, sc, "100.1", "103.1"), "a newer reply raises again")
	assert.Equal(t, 2, getMessage(t, s, "100.1").ReplyCount, "a lower bound until the fetch counts the thread")
}

func TestNoteLatestReplyBelowTheFetchedMarkClearsIt(t *testing.T) {
	s, sc := fetchedThread(t)
	// A reply posted during an outage, then a later one fetched live: the
	// mark moved past the missing reply.
	assert.True(t, noteLatestReply(t, s, sc, "100.1", "100.5"))
	p := getMessage(t, s, "100.1")
	assert.Equal(t, "101.1", p.LatestReply, "the latest reply stays")
	assert.Equal(t, 2, p.ReplyCount)
	assert.Empty(t, fetchedMark(t, s, "100.1"), "the whole thread is fetched again")
	targets, err := s.ThreadTargets(t.Context(), "T1", "C1", "", 10)
	require.NoError(t, err)
	require.Len(t, targets, 1)
	assert.False(t, noteLatestReply(t, s, sc, "100.1", "100.5"), "the pending whole fetch covers it")
}

func TestNoteLatestReplyOnTopLevelMessage(t *testing.T) {
	s, sc := withChannel(t)
	upsert(t, s, sc, Message{Conversation: "C1", TS: "100.1", Text: "no thread yet"})
	assert.True(t, noteLatestReply(t, s, sc, "100.1", "104.1"))
	p := getMessage(t, s, "100.1")
	assert.Equal(t, "100.1", p.ThreadTS)
	assert.Equal(t, 1, p.ReplyCount)
	assert.Equal(t, "104.1", p.LatestReply)
}

func TestRepairThreadStateComparesStoredReplies(t *testing.T) {
	s, sc := fetchedThread(t)
	assert.False(t, repairThreadState(t, s, sc, "100.1", 1, "101.1"), "Slack agrees with the stored replies")
	assert.False(t, repairThreadState(t, s, sc, "C1", 3, "101.1"), "no such parent")
	assert.False(t, repairThreadState(t, s, sc, "100.1", 0, ""), "no replies left: nothing to fetch")
	assert.Equal(t, "101.1", fetchedMark(t, s, "100.1"))

	assert.True(t, repairThreadState(t, s, sc, "100.1", 2, "101.1"), "one more reply than stored, same latest: a reply below the mark")
	p := getMessage(t, s, "100.1")
	assert.Equal(t, 2, p.ReplyCount)
	assert.Equal(t, "101.1", p.LatestReply)
	assert.Empty(t, fetchedMark(t, s, "100.1"))

	write(t, s, sc, func(tx *TeamTx) error { return tx.SetCheckpoint("C1", RepliesCheckpoint("100.1"), "101.1") })
	assert.True(t, repairThreadState(t, s, sc, "100.1", 1, "102.1"), "a newer latest reply")
	assert.Equal(t, "102.1", getMessage(t, s, "100.1").LatestReply)
	assert.Empty(t, fetchedMark(t, s, "100.1"))

	upsert(t, s, sc, Message{Conversation: "C1", TS: "102.1", Text: "r2", ThreadTS: "100.1"})
	write(t, s, sc, func(tx *TeamTx) error { return tx.SetCheckpoint("C1", RepliesCheckpoint("100.1"), "102.1") })
	assert.True(t, repairThreadState(t, s, sc, "100.1", 1, "102.1"), "fewer replies than stored: one was deleted")
	assert.Equal(t, 1, getMessage(t, s, "100.1").ReplyCount)
	assert.Empty(t, fetchedMark(t, s, "100.1"))
}
