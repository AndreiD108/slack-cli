package index

import (
	"context"
	"fmt"
	"strings"
)

// userWork turns a team's user changes into one pass per conversation whose
// chunks render one of the users, over those chunks' messages. The changes
// are acked with the last pass and fence the others, so a purge between
// read and write rolls each back; a crash before the last replays them,
// which rewrites nothing already current.
func (ix *Indexer) userWork(ctx context.Context, w work) ([]work, error) {
	args := []any{w.team}
	for _, u := range w.users {
		args = append(args, u)
	}
	rows, err := ix.store.Reader().QueryContext(ctx, `SELECT DISTINCT c.conversation_id, m.ts FROM chunk_users u
		JOIN chunks c ON c.id = u.chunk_id JOIN chunk_messages m ON m.chunk_id = c.id
		WHERE u.team_id = ? AND u.user_id IN (?`+strings.Repeat(", ?", len(w.users)-1)+`)
		ORDER BY c.conversation_id, m.ts`, args...)
	if err != nil {
		return nil, fmt.Errorf("read chunks naming changed users: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []work
	for rows.Next() {
		var conv, ts string
		if err := rows.Scan(&conv, &ts); err != nil {
			return nil, fmt.Errorf("read chunks naming changed users: %w", err)
		}
		if len(out) == 0 || out[len(out)-1].conv != conv {
			out = append(out, work{team: w.team, conv: conv, fence: w.ids})
		}
		last := &out[len(out)-1]
		last.ts = append(last.ts, ts)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read chunks naming changed users: %w", err)
	}
	if len(out) == 0 {
		out = append(out, work{team: w.team})
	}
	last := &out[len(out)-1]
	last.ids, last.fence = w.ids, nil
	return out, nil
}
