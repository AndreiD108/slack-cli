//go:build integration

package store

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Readers keep answering, with committed data only, while the writer runs a
// burst of large transactions.
func TestConcurrentReadsDuringWriteBurst(t *testing.T) {
	s, sc := withChannel(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	const batches, perBatch = 40, 250
	var reads atomic.Int64
	var readErr atomic.Value
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			last := 0
			for ctx.Err() == nil {
				var n int
				err := s.Reader().QueryRowContext(ctx, "SELECT COUNT(*) FROM messages").Scan(&n)
				if err != nil {
					if ctx.Err() == nil {
						readErr.Store(err)
					}
					return
				}
				if n%perBatch != 0 || n < last {
					readErr.Store(fmt.Errorf("read saw %d rows after %d: a partial or reverted batch", n, last))
					return
				}
				last = n
				reads.Add(1)
			}
		})
	}

	start := time.Now()
	for b := range batches {
		write(t, s, sc, func(tx *TeamTx) error {
			for i := range perBatch {
				ts := fmt.Sprintf("1700000000.%06d", b*perBatch+i)
				if _, err := tx.UpsertMessage(Message{Conversation: "C1", TS: ts, Text: "burst"}); err != nil {
					return err
				}
			}
			return nil
		})
	}
	elapsed := time.Since(start)
	cancel()
	wg.Wait()

	if err, _ := readErr.Load().(error); err != nil {
		require.NoError(t, err)
	}
	assert.Equal(t, batches*perBatch, count(t, s, "SELECT COUNT(*) FROM messages"))
	assert.Positive(t, reads.Load(), "readers made progress during %s of writes", elapsed)
	t.Logf("%d reads during %d writes in %s", reads.Load(), batches*perBatch, elapsed)
}
