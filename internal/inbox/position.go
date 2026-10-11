package inbox

import (
	"encoding/json"
	"strconv"
	"time"

	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// Cursor encodes a reusable journal position, never permission to acknowledge a batch.
func Cursor(p store.JournalPosition) string {
	scope, _ := json.Marshal(p.JournalIdentity)
	return (wire.Cursor{Command: wire.InboxPositionCommand, Scope: string(scope), After: strconv.FormatInt(p.Sequence, 10), Dir: wire.CursorNewer}).Encode()
}

func start(t *store.TeamTx, b store.JournalBounds, q wire.InboxRequest) (store.JournalPosition, Start, error) {
	p := b.Head
	s := Start{Mode: "now"}
	if q.Since != "" && q.Cursor != "" {
		return p, s, usage("--since and --cursor are mutually exclusive")
	}
	if q.Cursor != "" {
		s.Mode, s.RequestedCursor = "cursor", q.Cursor
		scope, _ := json.Marshal(b.Head.JournalIdentity)
		c, err := wire.DecodeCursor(q.Cursor, wire.InboxPositionCommand, string(scope))
		if err != nil {
			return p, s, usage("cursor is malformed or belongs to another archive identity")
		}
		seq, err := strconv.ParseInt(c.After, 10, 64)
		if err != nil || seq < 0 || seq > b.Head.Sequence || c.Dir != wire.CursorNewer || c.ID != "" {
			return p, s, usage("cursor is outside recorded history")
		}
		p.Sequence = seq
		if err := t.ValidateJournalPosition(p); err != nil {
			return p, s, usage("cursor is not a position in this identity's journal")
		}
	} else if q.Since != "" {
		at, err := time.Parse(time.RFC3339Nano, q.Since)
		if err != nil {
			return p, s, usage("since must be an RFC 3339 instant with a timezone")
		}
		at = at.UTC()
		s.Mode, s.RequestedAt = "since", &at
		effective := at
		if at.Before(b.StartedAt) {
			effective = b.StartedAt
			s.Adjustment = "clamped_to_recording_start"
		}
		s.EffectiveAt = &effective
		p, err = t.JournalAt(b.Head.JournalIdentity, effective)
		if err != nil {
			return p, s, err
		}
	} else {
		at := t.Now().UTC()
		s.EffectiveAt = &at
	}
	return p, s, nil
}

func usage(message string) error {
	return failure.New(failure.Usage, message, "see `slack-cli inbox create --help`; use a cursor from this login's inbox or pass --since")
}

func item(v Inbox, b store.JournalBounds) wire.Inbox {
	kinds := make([]string, len(v.EventTypes))
	for i, k := range v.EventTypes {
		kinds[i] = string(k)
	}
	p := v.Position
	p.Sequence = v.StartSequence
	var webhook *wire.InboxWebhook
	if v.Webhook != nil {
		w := v.Webhook.InboxWebhook
		webhook = &w
	}
	return wire.Inbox{
		Webhook: webhook,
		Name:    v.Name, Generation: v.Generation, EventTypes: kinds, Cursor: Cursor(v.Position),
		Start:              wire.InboxStart{Mode: v.Start.Mode, RequestedAt: v.Start.RequestedAt, RequestedCursor: v.Start.RequestedCursor, EffectiveAt: v.Start.EffectiveAt, Cursor: Cursor(p), Adjustment: v.Start.Adjustment},
		RecordingStartedAt: b.StartedAt, CreatedAt: v.CreatedAt, UpdatedAt: v.UpdatedAt, LastCollectedAt: v.LastCollectedAt, LastAcknowledgedAt: v.LastAcknowledgedAt,
		PendingCount: v.PendingCount, DeliveryMode: v.DeliveryMode, DeliveryState: v.DeliveryState,
	}
}
