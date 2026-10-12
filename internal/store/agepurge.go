package store

import "fmt"

// AgePurged reports an age purge.
type AgePurged struct {
	Messages    int64 // messages deleted
	ThreadsKept int64 // threads kept whole for a message at or after the cutoff
	// Cutoffs maps each conversation with a cutoff to it; a conversation
	// emptied by Cutoffs.UnjoinedAll is absent.
	Cutoffs map[string]string
}

// PurgeOlder deletes the team's messages older than their conversation's
// cutoff, keeping threads whole (selectPurge), with their reactions, files,
// journal rows, and search chunks. It queues a rebuild of each touched
// conversation's chunks and a vector reset. Coverage that reached below a
// cutoff now ends there, capped; emptied unjoined channels lose their
// coverage range and history checkpoints. The caller stops the team's
// writers and the search index first and clamps sync cursors in this
// transaction.
func (t *TeamTx) PurgeOlder(c Cutoffs) (AgePurged, error) {
	var out AgePurged
	if err := selectPurge(t, c); err != nil {
		return out, err
	}
	steps := []struct {
		name  string
		query string
	}{
		{"journal mark", `UPDATE journal_scopes SET purged_through = MAX(purged_through, COALESCE((SELECT MAX(j.sequence)
			FROM change_journal j JOIN temp.purge_victims v ON v.conversation_id = j.conversation_id AND v.ts = j.ts
			WHERE j.team_id = journal_scopes.team_id AND j.user_id = journal_scopes.user_id), 0)),
			purged_recorded_at = MAX(purged_recorded_at, COALESCE((SELECT MAX(recorded_at) FROM change_journal), 0))
			WHERE team_id = ?`},
		{"journal", `DELETE FROM change_journal WHERE team_id = ? AND (conversation_id, ts) IN
			(SELECT conversation_id, ts FROM temp.purge_victims)`},
		// Chunk members and users cascade; FTS rows go by trigger.
		{"chunks", `DELETE FROM chunks WHERE id IN (SELECT DISTINCT cm.chunk_id FROM chunk_messages cm
			JOIN temp.purge_victims v ON v.conversation_id = cm.conversation_id AND v.ts = cm.ts WHERE cm.team_id = ?)`},
		{"replies checkpoints", `DELETE FROM checkpoints WHERE team_id = ? AND (conversation_id, kind) IN
			(SELECT conversation_id, 'replies:' || ts FROM temp.purge_victims)`},
	}
	for _, s := range steps {
		if _, err := t.exec(s.query, t.team); err != nil {
			return out, fmt.Errorf("age purge %s: %w", s.name, err)
		}
	}
	if err := t.queueRebuilds(); err != nil {
		return out, err
	}
	// Reactions and files cascade.
	res, err := t.exec(`DELETE FROM messages WHERE team_id = ? AND (conversation_id, ts) IN
		(SELECT conversation_id, ts FROM temp.purge_victims)`, t.team)
	if err != nil {
		return out, fmt.Errorf("age purge messages: %w", err)
	}
	if out.Messages, err = res.RowsAffected(); err != nil {
		return out, fmt.Errorf("age purge messages: %w", err)
	}
	if err := t.clampCoverage(); err != nil {
		return out, err
	}
	if out.ThreadsKept, err = threadsKept(t); err != nil {
		return out, err
	}
	if out.Cutoffs, err = purgeCutoffs(t); err != nil {
		return out, err
	}
	if err := dropPurgeTables(t); err != nil {
		return out, err
	}
	t.journalChanged, t.coverageChanged = true, true
	return out, nil
}

// queueRebuilds re-chunks every conversation that lost a message and resets
// the team's vectors: rebuild passes queue no per-chunk vector work.
func (t *TeamTx) queueRebuilds() error {
	rows, err := t.tx.QueryContext(t.ctx, "SELECT DISTINCT conversation_id FROM temp.purge_victims")
	if err != nil {
		return fmt.Errorf("age purge rebuilds: %w", err)
	}
	var touched []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return fmt.Errorf("age purge rebuilds: %w", err)
		}
		touched = append(touched, id)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("age purge rebuilds: %w", err)
	}
	for _, id := range touched {
		if err := t.enqueue(t.team, id, "", "", OpRebuild); err != nil {
			return err
		}
	}
	if len(touched) == 0 {
		return nil
	}
	if _, err := t.exec("INSERT INTO embed_backlog (team_id, op, enqueued_at) VALUES (?, 'reset', ?)",
		t.team, t.now.UnixMilli()); err != nil {
		return fmt.Errorf("age purge rebuilds: %w", err)
	}
	return nil
}

// clampCoverage moves coverage that reached below its cutoff up to it,
// capped: the range below is no longer stored and never fetched again. A row
// whose whole range lies below ends at its newest bound. An emptied unjoined
// channel loses its range, rescan time, and history checkpoints, so it reads
// from scratch once its history is read again.
func (t *TeamTx) clampCoverage() error {
	now := t.now.UnixMilli()
	steps := []struct {
		name  string
		query string
		args  []any
	}{
		{"coverage clamp", `UPDATE coverage SET history_exhausted = 1, history_capped = 1, updated_at = ?,
			oldest_ts = CASE WHEN newest_ts IS NOT NULL AND newest_ts < p.cutoff THEN newest_ts ELSE p.cutoff END
			FROM temp.purge_cutoffs p
			WHERE coverage.team_id = ? AND coverage.conversation_id = p.conversation_id AND p.everything = 0
			AND coverage.oldest_ts IS NOT NULL AND coverage.oldest_ts < p.cutoff`, []any{now, t.team}},
		{
			"coverage reset", `UPDATE coverage SET oldest_ts = NULL, newest_ts = NULL, history_exhausted = 0,
			history_capped = 0, last_rescan_at = NULL, updated_at = ?
			WHERE team_id = ? AND conversation_id IN (SELECT conversation_id FROM temp.purge_cutoffs WHERE everything = 1)`,
			[]any{now, t.team},
		},
		{"history checkpoints", `DELETE FROM checkpoints WHERE team_id = ?
			AND conversation_id IN (SELECT conversation_id FROM temp.purge_cutoffs WHERE everything = 1)
			AND (kind = ? OR kind LIKE 'replies:%')`, []any{t.team, HistoryCheckpoint}},
	}
	for _, s := range steps {
		if _, err := t.exec(s.query, s.args...); err != nil {
			return fmt.Errorf("age purge %s: %w", s.name, err)
		}
	}
	return nil
}

func purgeCutoffs(t *TeamTx) (map[string]string, error) {
	rows, err := t.tx.QueryContext(t.ctx, "SELECT conversation_id, cutoff FROM temp.purge_cutoffs WHERE everything = 0")
	if err != nil {
		return nil, fmt.Errorf("age purge cutoffs: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]string{}
	for rows.Next() {
		var id, cutoff string
		if err := rows.Scan(&id, &cutoff); err != nil {
			return nil, fmt.Errorf("age purge cutoffs: %w", err)
		}
		out[id] = cutoff
	}
	return out, rows.Err()
}
