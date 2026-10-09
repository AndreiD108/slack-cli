package store

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCollapsePerContainer(t *testing.T) {
	var changes []Change
	for i := range 999 {
		changes = append(changes, Change{ID: int64(i + 1), TeamID: "T1", ConversationID: "C1", TS: fmt.Sprintf("1700000000.%06d", i), Op: OpInsert})
	}
	changes = append(changes,
		Change{ID: 1000, TeamID: "T1", ConversationID: "C1", ThreadTS: "1.0", TS: "1.0", Op: OpInsert},
		Change{ID: 1001, TeamID: "T1", ConversationID: "C1", ThreadTS: "1.0", TS: "1.0", Op: OpEdit},
		Change{ID: 1002, TeamID: "T1", ConversationID: "C1", Op: OpTier},
	)
	passes := Collapse(changes)
	require.Len(t, passes, 2)
	assert.Len(t, passes[0].TS, 999)
	assert.Equal(t, []Op{OpInsert, OpTier}, passes[0].Ops)
	assert.Len(t, passes[0].IDs, 1000)
	assert.Equal(t, "1.0", passes[1].ThreadTS)
	assert.Equal(t, []string{"1.0"}, passes[1].TS)
	assert.Equal(t, []Op{OpInsert, OpEdit}, passes[1].Ops)
}

// consume is a consumer that writes through the single writer while it drains.
func consume(ctx context.Context, s *Store, acked chan<- int) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.Changed():
		}
		for {
			changes, err := s.PendingChanges(ctx, 100)
			if err != nil || len(changes) == 0 {
				break
			}
			ids := make([]int64, len(changes))
			for i, c := range changes {
				ids[i] = c.ID
			}
			if err := s.Write(ctx, func(tx *Tx) error {
				// A derived write in the same transaction as the ack.
				if _, err := tx.SQL().ExecContext(ctx, "UPDATE workspaces SET updated_at = updated_at + 1"); err != nil {
					return err
				}
				return tx.AckChanges(ids)
			}); err != nil {
				return
			}
			acked <- len(ids)
		}
	}
}

func TestConsumerWritingDuringDrainDoesNotDeadlock(t *testing.T) {
	s, sc := withChannel(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	acked := make(chan int, 1000)
	go consume(ctx, s, acked)

	done := make(chan error, 1)
	go func() {
		for i := range 300 {
			if err := s.WriteTeam(ctx, sc, func(tx *TeamTx) error {
				_, err := tx.UpsertMessage(Message{Conversation: "C1", TS: fmt.Sprintf("1700000000.%06d", i), Text: "m"})
				return err
			}); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	total := 0
	deadline := time.After(20 * time.Second)
	for total < 300 {
		select {
		case n := <-acked:
			total += n
		case <-deadline:
			t.Fatalf("consumer acked %d of 300 changes; producer or consumer is stuck", total)
		}
	}
	require.NoError(t, <-done)
	assert.Zero(t, count(t, s, "SELECT COUNT(*) FROM pending_changes"))
}

func TestDrainOnStartAfterCrash(t *testing.T) {
	dir := t.TempDir()
	s := openAt(t, dir)
	sc := bind(t, s, "T1", 1)
	write(t, s, sc, func(tx *TeamTx) error {
		if err := tx.UpsertConversation(Conversation{ID: "C1", Kind: KindPrivate, Joined: true}); err != nil {
			return err
		}
		_, err := tx.UpsertMessage(Message{Conversation: "C1", TS: "1700000000.000100", Text: "kept"})
		return err
	})
	// Crash: the signal is never consumed and the process ends.
	require.NoError(t, s.Close())

	s = openAt(t, filepath.Clean(dir))
	select {
	case <-s.Changed():
	default:
		t.Fatal("Open signals the consumer so it drains rows left by a crash")
	}
	changes, err := s.PendingChanges(t.Context(), 10)
	require.NoError(t, err)
	require.Len(t, changes, 1)
	assert.Equal(t, OpInsert, changes[0].Op)
	assert.Equal(t, "1700000000.000100", changes[0].TS)
}

func TestUserNameChangesQueueOneUserChange(t *testing.T) {
	s := openTest(t)
	sc := bind(t, s, "T1", 1)
	upsert := func(u User) {
		write(t, s, sc, func(tx *TeamTx) error { return tx.UpsertUser(u) })
	}
	queued := func() []Change {
		changes, err := s.PendingChanges(t.Context(), 10)
		require.NoError(t, err)
		return changes
	}
	u := User{ID: "U1", Name: "ana", RealName: "Ana P", DisplayName: "Ana"}
	upsert(u)
	changes := queued()
	require.Len(t, changes, 1, "a new user")
	assert.Equal(t, OpUser, changes[0].Op)
	assert.Equal(t, "U1", changes[0].UserID)
	assert.Empty(t, changes[0].ConversationID)

	u.Deleted = true
	upsert(u)
	assert.Len(t, queued(), 1, "a change that renders no differently")
	u.DisplayName = "Anna"
	upsert(u)
	upsert(User{ID: "U2", Name: "bob"})
	changes = queued()
	require.Len(t, changes, 3)
	passes := Collapse(changes)
	require.Len(t, passes, 1, "one pass for the team's user changes")
	assert.Equal(t, []string{"U1", "U2"}, passes[0].Users)
	assert.Equal(t, []Op{OpUser}, passes[0].Ops)
}
