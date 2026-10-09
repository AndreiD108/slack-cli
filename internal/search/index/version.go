package index

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/AndreiD108/slack-cli/internal/search/chunker"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// CheckVersions rebuilds every workspace whose chunks were built by another
// chunker version, or never built while it holds messages. In one
// transaction per workspace: its chunks are dropped, one rebuild change is
// queued per conversation, its backlog is replaced by one reset, and the
// version is recorded. The drain then rebuilds, and a crash resumes from the
// queued rows.
func (ix *Indexer) CheckVersions(ctx context.Context) error {
	teams, err := strings1(ctx, ix.store.Reader(), "SELECT team_id FROM workspaces ORDER BY team_id")
	if err != nil {
		return fmt.Errorf("list workspaces: %w", err)
	}
	for _, team := range teams {
		if err := ix.store.Write(ctx, func(tx *store.Tx) error { return ix.checkVersion(tx, team) }); err != nil {
			return err
		}
	}
	return nil
}

func (ix *Indexer) checkVersion(tx *store.Tx, team string) error {
	ctx, db := tx.Context(), tx.SQL()
	var version int
	err := db.QueryRowContext(ctx, "SELECT version FROM chunker_versions WHERE team_id = ?", team).Scan(&version)
	switch {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return fmt.Errorf("read chunker version of %s: %w", team, err)
	case version == chunker.Version:
		return nil
	}
	var messages bool
	if err := db.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM messages WHERE team_id = ?)", team).Scan(&messages); err != nil {
		return fmt.Errorf("read messages of %s: %w", team, err)
	}
	now := ix.now().UnixMilli()
	steps := []struct {
		query string
		args  []any
	}{
		{
			"INSERT INTO chunker_versions (team_id, version) VALUES (?, ?) ON CONFLICT DO UPDATE SET version = excluded.version",
			[]any{team, chunker.Version},
		},
	}
	if messages || version != 0 {
		ix.log.Info("rebuilding search chunks", "team", team, "chunker_version", chunker.Version, "stored_version", version)
		steps = append(steps, []struct {
			query string
			args  []any
		}{
			{"DELETE FROM chunks WHERE team_id = ?", []any{team}},
			{"DELETE FROM embed_backlog WHERE team_id = ?", []any{team}},
			{"INSERT INTO embed_backlog (team_id, op, enqueued_at) VALUES (?, 'reset', ?)", []any{team, now}},
			{`INSERT INTO pending_changes (team_id, conversation_id, op, enqueued_at)
				SELECT team_id, id, 'rebuild', ? FROM conversations WHERE team_id = ? ORDER BY id`, []any{now, team}},
		}...)
	}
	for _, s := range steps {
		if _, err := db.ExecContext(ctx, s.query, s.args...); err != nil {
			return fmt.Errorf("rebuild search chunks of %s: %w", team, err)
		}
	}
	return nil
}
