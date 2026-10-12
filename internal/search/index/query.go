package index

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"

	"github.com/AndreiD108/slack-cli/internal/store"
)

// CROSS JOIN keeps the small user-change queue ahead of the archive indexes.
const pendingConversations = `SELECT conversation_id FROM pending_changes WHERE team_id = ?1
		AND conversation_id <> ''
	UNION SELECT c.conversation_id
		FROM (SELECT DISTINCT user_id FROM pending_changes WHERE team_id = ?1 AND op = 'user') p
		CROSS JOIN chunk_users u ON u.team_id = ?1 AND u.user_id = p.user_id
		CROSS JOIN chunks c ON c.id = u.chunk_id`

// Pending returns the team's conversations with changes not yet indexed,
// including those whose chunks name a user with a queued change; search
// reports them as hydrating.
func Pending(ctx context.Context, db *sql.DB, team string) (map[string]bool, error) {
	ids, err := strings1(ctx, db, pendingConversations, team)
	if err != nil {
		return nil, fmt.Errorf("read pending changes: %w", err)
	}
	out := make(map[string]bool, len(ids))
	for _, id := range ids {
		out[id] = true
	}
	return out, nil
}

// LexicalQuery selects chunks from one tier's full-text table. Entries in
// one filter are alternatives; filters combine with AND; an empty filter
// selects everything.
type LexicalQuery struct {
	TeamID        string
	Tier          store.Tier
	Terms         []string // matched as an OR of quoted terms
	All           bool     // AND instead: every term must appear
	Conversations []string
	Kinds         []store.Kind
	Authors       []string
	Since, Until  string // Slack ts bounds on the chunk's span; "" is open
	Limit         int
}

// Candidate is one matching chunk, best first by bm25.
type Candidate struct {
	ChunkID int64
	Rank    float64 // bm25, lower is better; comparable within one tier only
}

// Querier is a pool or a transaction.
type Querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// Lexical returns up to q.Limit candidates. Filters apply inside the query,
// before ranking.
func Lexical(ctx context.Context, db Querier, q LexicalQuery) ([]Candidate, error) {
	if len(q.Terms) == 0 || q.Limit <= 0 {
		return nil, nil
	}
	table := "chunks_fts_" + string(q.Tier)
	if q.Tier == "" {
		table = "chunks_fts_joined"
	}
	where := []string{table + " MATCH ?", "c.team_id = ?"}
	args := []any{match(q.Terms, q.All), q.TeamID}
	in := func(column string, values []string) {
		if len(values) == 0 {
			return
		}
		where = append(where, column+" IN (?"+strings.Repeat(", ?", len(values)-1)+")")
		for _, v := range values {
			args = append(args, v)
		}
	}
	in("c.conversation_id", q.Conversations)
	kinds := make([]string, len(q.Kinds))
	for i, k := range q.Kinds {
		kinds[i] = string(k)
	}
	in("c.conversation_kind", kinds)
	if len(q.Authors) > 0 {
		where = append(where, "EXISTS (SELECT 1 FROM json_each(c.author_ids) a WHERE a.value IN (?"+
			strings.Repeat(", ?", len(q.Authors)-1)+"))")
		for _, a := range q.Authors {
			args = append(args, a)
		}
	}
	if q.Since != "" {
		where = append(where, "c.ts_max >= ?")
		args = append(args, q.Since)
	}
	if q.Until != "" {
		where = append(where, "c.ts_min <= ?")
		args = append(args, q.Until)
	}
	// Keep FTS first: date indexes otherwise make SQLite scan historical chunks before matching.
	rows, err := db.QueryContext(ctx, "SELECT c.id, bm25("+table+") FROM "+table+
		" CROSS JOIN chunks c NOT INDEXED ON c.id = "+table+".rowid WHERE "+strings.Join(where, " AND ")+
		" ORDER BY bm25("+table+"), c.id LIMIT ?", append(args, q.Limit)...)
	if err != nil {
		return nil, fmt.Errorf("search chunks: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Candidate
	for rows.Next() {
		var c Candidate
		if err := rows.Scan(&c.ChunkID, &c.Rank); err != nil {
			return nil, fmt.Errorf("search chunks: %w", err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// match is the full-text expression for terms: each quoted, so no term is
// query syntax, joined with OR, or with AND when all is set.
func match(terms []string, all bool) string {
	quoted := make([]string, len(terms))
	for i, t := range terms {
		quoted[i] = `"` + strings.ReplaceAll(t, `"`, `""`) + `"`
	}
	join := " OR "
	if all {
		join = " AND "
	}
	return strings.Join(quoted, join)
}

// HoldingAll returns the chunks among ids whose indexed text holds every
// term, matched by the full-text index itself so the rule is the keyword
// leg's. A chunk's text is in the table of its tier, so every tier is asked.
func HoldingAll(ctx context.Context, db Querier, team string, ids []int64, terms []string) (map[int64]bool, error) {
	out := map[int64]bool{}
	if len(ids) == 0 || len(terms) == 0 {
		return out, nil
	}
	for _, tier := range []store.Tier{store.TierJoined, store.TierUnjoined, store.TierMonitoring} {
		table := "chunks_fts_" + string(tier)
		for batch := range slices.Chunk(ids, 500) {
			args := []any{match(terms, true), team}
			for _, id := range batch {
				args = append(args, id)
			}
			rows, err := db.QueryContext(ctx, "SELECT c.id FROM "+table+" JOIN chunks c ON c.id = "+table+
				".rowid WHERE "+table+" MATCH ? AND c.team_id = ? AND c.id IN (?"+strings.Repeat(", ?", len(batch)-1)+")", args...)
			if err != nil {
				return nil, fmt.Errorf("match chunk terms: %w", err)
			}
			for rows.Next() {
				var id int64
				if err := rows.Scan(&id); err != nil {
					_ = rows.Close()
					return nil, fmt.Errorf("match chunk terms: %w", err)
				}
				out[id] = true
			}
			_ = rows.Close()
			if err := rows.Err(); err != nil {
				return nil, fmt.Errorf("match chunk terms: %w", err)
			}
		}
	}
	return out, nil
}
