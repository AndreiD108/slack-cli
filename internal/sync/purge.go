package sync

import (
	"encoding/json"
	"fmt"

	authreg "github.com/AndreiD108/slack-cli/internal/auth"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// PurgeCutoffs are an age purge's cutoffs under h: each kind's effective
// history floor, and unjoined override 0 as every unjoined message.
func PurgeCutoffs(h authreg.History) store.Cutoffs {
	return store.Cutoffs{Member: floorTS(h.Floor(false)), Unjoined: floorTS(h.Floor(true)), UnjoinedAll: h.UnjoinedOff()}
}

// ClampCursors moves the history cursors of an age purge's conversations up
// to their cutoff (store.AgePurged.Cutoffs), in the purge's transaction: a
// pass resumes from the cutoff, and a kept range wholly below it is dropped.
// Nothing is marked paged or done.
func ClampCursors(tx *store.TeamTx, cutoffs map[string]string) error {
	stored, err := tx.Checkpoints(store.HistoryCheckpoint)
	if err != nil {
		return err
	}
	for conversation, raw := range stored {
		cut, ok := cutoffs[conversation]
		if !ok {
			continue
		}
		var c cursor
		if err := json.Unmarshal([]byte(raw), &c); err != nil {
			return fmt.Errorf("clamp history cursor of %s: %w", conversation, err)
		}
		if !clampCursor(&c, cut) {
			continue
		}
		b, err := json.Marshal(c)
		if err != nil {
			return err
		}
		if err := tx.SetCheckpoint(conversation, store.HistoryCheckpoint, string(b)); err != nil {
			return err
		}
	}
	return nil
}

// clampCursor raises c's bounds below cut to it and reports a change.
func clampCursor(c *cursor, cut string) bool {
	changed := false
	raise := func(ts *string) {
		if *ts != "" && *ts < cut {
			*ts, changed = cut, true
		}
	}
	raise(&c.Floor)
	raise(&c.Bottom)
	if k := c.Keep; k != nil {
		switch {
		case k.Newest < cut:
			c.Keep, changed = nil, true
		case k.Oldest < cut:
			k.Oldest, k.Exhausted, k.Capped, changed = cut, true, true, true
		}
	}
	return changed
}
