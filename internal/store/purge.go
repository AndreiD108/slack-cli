package store

import (
	"context"
	"fmt"
	"strings"
)

// Purge deletes every row of team from every table that has a team_id
// column, binding included, in one transaction. It returns the row counts
// per table before the delete; tables with no rows of the team are omitted.
// Stop the team's writers first: WriteTeam fails as unbound afterwards.
func (s *Store) Purge(ctx context.Context, team string) (map[string]int64, error) {
	deleted := map[string]int64{}
	err := s.Write(ctx, func(t *Tx) error {
		tables, err := teamTables(t)
		if err != nil {
			return err
		}
		// Children cascade from parents; checking at commit lets any order work.
		if _, err := t.exec("PRAGMA defer_foreign_keys = ON"); err != nil {
			return fmt.Errorf("purge: %w", err)
		}
		for _, table := range tables {
			var n int64
			if err := t.queryRow("SELECT COUNT(*) FROM "+quoteIdent(table)+" WHERE team_id = ?", team).Scan(&n); err != nil {
				return fmt.Errorf("purge %s: %w", table, err)
			}
			if n > 0 {
				deleted[table] = n
			}
		}
		for _, table := range tables {
			if _, err := t.exec("DELETE FROM "+quoteIdent(table)+" WHERE team_id = ?", team); err != nil {
				return fmt.Errorf("purge %s: %w", table, err)
			}
		}
		// The vector copy outlives the chunks; a reset with no chunks left drops it.
		if _, err := t.exec("INSERT INTO embed_backlog (team_id, op, enqueued_at) VALUES (?, 'reset', ?)",
			team, t.now.UnixMilli()); err != nil {
			return fmt.Errorf("purge: %w", err)
		}
		t.journalChanged = true
		return nil
	})
	if err != nil {
		return nil, err
	}
	return deleted, nil
}

// teamTables lists every table with a team_id column. A new table without
// one fails TestEveryTableHasTeamID instead of escaping the purge.
func teamTables(t *Tx) ([]string, error) {
	rows, err := t.tx.QueryContext(t.ctx, `SELECT m.name FROM sqlite_schema m
		JOIN pragma_table_info(m.name) c ON c.name = 'team_id'
		WHERE m.type = 'table' ORDER BY m.name`)
	if err != nil {
		return nil, fmt.Errorf("list tables: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("list tables: %w", err)
		}
		out = append(out, name)
	}
	return out, rows.Err()
}

func quoteIdent(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}
