package coverage

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// Querier reads many rows; *sql.DB and *sql.Tx satisfy it.
type Querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// Listed is a conversation's coverage with the conversation facts sync
// planning needs.
type Listed struct {
	Row
	Kind     string // store.Kind value
	Joined   bool
	Archived bool
	Created  int64  // Slack's unix seconds; 0 when unknown
	LatestTS string // newest stored message; "" when none
	// SteppedAt is when a history step last committed; zero before one.
	SteppedAt time.Time
}

// List returns every conversation of the team that has a coverage row.
func List(ctx context.Context, db Querier, team string) ([]Listed, error) {
	rows, err := db.QueryContext(ctx, `SELECT c.id, c.kind, c.joined, c.archived, c.created,
			COALESCE(v.oldest_ts, ''), COALESCE(v.newest_ts, ''), v.history_exhausted, v.history_capped, v.state,
			COALESCE(v.reason, ''), v.last_rescan_at, v.stepped_at,
			COALESCE((SELECT MAX(m.ts) FROM messages m WHERE m.team_id = c.team_id AND m.conversation_id = c.id), '')
		FROM conversations c JOIN coverage v ON v.team_id = c.team_id AND v.conversation_id = c.id
		WHERE c.team_id = ? ORDER BY c.id`, team)
	if err != nil {
		return nil, fmt.Errorf("list coverage: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Listed
	for rows.Next() {
		l := Listed{Row: Row{TeamID: team}}
		var joined, archived, exhausted, capped int
		var rescan, stepped sql.NullInt64
		if err := rows.Scan(&l.ConversationID, &l.Kind, &joined, &archived, &l.Created,
			&l.OldestTS, &l.NewestTS, &exhausted, &capped, &l.State, &l.Reason, &rescan, &stepped, &l.LatestTS); err != nil {
			return nil, fmt.Errorf("list coverage: %w", err)
		}
		l.Joined, l.Archived, l.HistoryExhausted, l.HistoryCapped = joined == 1, archived == 1, exhausted == 1, capped == 1
		l.LastRescanAt = millis(rescan)
		if stepped.Valid {
			l.SteppedAt = time.Unix(0, stepped.Int64)
		}
		out = append(out, l)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list coverage: %w", err)
	}
	return out, nil
}
