package store

import (
	"database/sql"
	"errors"
	"fmt"

	"github.com/AndreiD108/slack-cli/internal/coverage"
)

// Kind is a conversation kind.
type Kind string

// Conversation kinds.
const (
	KindChannel Kind = "channel"  // public channel
	KindPrivate Kind = "private"  // private channel
	KindDM      Kind = "dm"       // direct message
	KindGroupDM Kind = "group_dm" // multi-person direct message
)

// Tier is the search index a conversation's chunks belong to.
type Tier string

// Search tiers.
const (
	TierJoined     Tier = "joined"
	TierUnjoined   Tier = "unjoined"
	TierMonitoring Tier = "monitoring" // keyword-only; default search skips it
)

// TierOf is the only tier derivation: a monitoring conversation is in the
// monitoring tier whatever its membership; otherwise a public channel the
// member is not in is unjoined, and everything else, including a private
// channel the member has left, is joined.
func TierOf(kind Kind, joined, monitoring bool) Tier {
	switch {
	case monitoring:
		return TierMonitoring
	case UnjoinedPublic(kind, joined):
		return TierUnjoined
	}
	return TierJoined
}

// UnjoinedPublic reports whether a conversation is a public channel the
// member is not in: the unjoined search tier and the unjoined history days
// both select it.
func UnjoinedPublic(kind Kind, joined bool) bool { return kind == KindChannel && !joined }

// SetMembership is the only writer of conversations.joined. A repeat
// observation is a no-op. A flip sets the coverage state in the same
// transaction (hydrating on join, stale on leaving a public channel,
// partial/left_private otherwise), deletes the history checkpoint, bumps
// the membership revision, and queues a tier change for the search index when the derived tier moved. It
// reports whether the flag flipped.
func (t *TeamTx) SetMembership(conversation string, joined bool) (bool, error) {
	var kind Kind
	var stored int
	var monitoring bool
	err := t.queryRow("SELECT kind, joined, "+monitoredExpr+" FROM conversations WHERE team_id = ? AND id = ?",
		t.team, conversation).Scan(&kind, &stored, &monitoring)
	if errors.Is(err, sql.ErrNoRows) {
		return false, fmt.Errorf("set membership of %s: %w", conversation, ErrNotFound)
	}
	if err != nil {
		return false, fmt.Errorf("set membership of %s: %w", conversation, err)
	}
	if (stored == 1) == joined {
		return false, nil
	}
	if _, err := t.exec("UPDATE conversations SET joined = ?, updated_at = ? WHERE team_id = ? AND id = ?",
		boolInt(joined), t.now.UnixMilli(), t.team, conversation); err != nil {
		return false, fmt.Errorf("set membership of %s: %w", conversation, err)
	}
	if err := coverage.OnMembership(t.ctx, t.tx, t.team, conversation, joined, kind == KindChannel, t.now); err != nil {
		return false, err
	}
	if _, err := t.exec("DELETE FROM checkpoints WHERE team_id = ? AND conversation_id = ? AND kind = ?",
		t.team, conversation, HistoryCheckpoint); err != nil {
		return false, fmt.Errorf("set membership of %s: %w", conversation, err)
	}
	if _, err := t.exec(`INSERT INTO checkpoints (team_id, conversation_id, kind, cursor, updated_at) VALUES (?, ?, ?, '1', ?)
		ON CONFLICT (team_id, conversation_id, kind) DO UPDATE SET cursor = CAST(CAST(cursor AS INTEGER) + 1 AS TEXT), updated_at = excluded.updated_at`,
		t.team, conversation, MembershipCheckpoint, t.now.UnixMilli()); err != nil {
		return false, fmt.Errorf("set membership of %s: %w", conversation, err)
	}
	t.MarkCoverage()
	if TierOf(kind, joined, monitoring) != TierOf(kind, !joined, monitoring) {
		if err := t.enqueue(t.team, conversation, "", "", OpTier); err != nil {
			return false, err
		}
	}
	return true, nil
}
