package live

import (
	"context"

	"github.com/AndreiD108/slack-cli/internal/coverage"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// OpenDisconnectGaps records, in one transaction, a disconnect gap for every
// member conversation: changes from its live checkpoint or its coverage's
// newest end, whichever is later, may be missing. A conversation with
// neither has nothing stored to reconcile and gets none. It reports how many
// gaps it opened.
func OpenDisconnectGaps(ctx context.Context, st *store.Store, scope store.Scope) (int, error) {
	n := 0
	err := st.WriteTeam(ctx, scope, func(tx *store.TeamTx) error {
		n = 0
		rows, err := coverage.List(ctx, tx.SQL(), tx.Team())
		if err != nil {
			return err
		}
		for i := range rows {
			r := &rows[i]
			if !r.Joined {
				continue
			}
			live, _, err := tx.Checkpoint(r.ConversationID, store.LiveCheckpoint)
			if err != nil {
				return err
			}
			from := r.NewestTS
			if store.CompareTS(live, from) > 0 {
				from = live
			}
			if from == "" {
				continue
			}
			if _, err := coverage.OpenGap(ctx, tx.SQL(), tx.Team(), r.ConversationID, coverage.ReasonDisconnect, from, tx.Now()); err != nil {
				return err
			}
			n++
		}
		if n > 0 {
			tx.MarkCoverage()
		}
		return nil
	})
	return n, err
}

// openApplyGap records that an event on conversation could not be applied,
// from ts when the event named a message. Conversations without coverage
// are left to the next listing.
func openApplyGap(ctx context.Context, st *store.Store, scope store.Scope, conversation, ts string) error {
	return st.WriteTeam(ctx, scope, func(tx *store.TeamTx) error {
		if _, ok, err := coverage.Get(ctx, tx.SQL(), tx.Team(), conversation); err != nil || !ok {
			return err
		}
		if _, err := coverage.OpenGap(ctx, tx.SQL(), tx.Team(), conversation, coverage.ReasonApplyFailed, ts, tx.Now()); err != nil {
			return err
		}
		tx.MarkCoverage()
		return nil
	})
}
