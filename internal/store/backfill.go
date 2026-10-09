package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/AndreiD108/slack-cli/internal/config"
	"github.com/AndreiD108/slack-cli/internal/normalize"
)

// backfillBatch is the rows one backfill transaction covers; a test lowers
// it to interrupt between batches.
var backfillBatch = 2000

const backfillContent = "messages.content"

// backfillMessageContent is migration 0011's Go step: every message row gets
// text with its blocks folded in, bot_name, and attachments derived from raw,
// with raw and blocks cleared on the way. A row whose index input changes
// (text gained block-only references, or the bot label the index rendered
// from raw differs from bot_name) gets a revision bump and an edit in
// pending_changes, so its chunks are rebuilt; the rest keep their revision
// and chunks. Batches by rowid commit one at a time with the rowid reached in
// backfill_progress, so a daemon stopped midway continues from there; 0011's
// SQL drops the columns only after this returns.
func backfillMessageContent(ctx context.Context, db *sql.DB, log *slog.Logger) error {
	start := time.Now()
	var last int64
	err := db.QueryRowContext(ctx, "SELECT last_rowid FROM backfill_progress WHERE name = ?", backfillContent).Scan(&last)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("read backfill progress: %w", err)
	}
	var rows, reindexed int
	for {
		b, err := backfillContentBatch(ctx, db, last)
		if err != nil {
			return err
		}
		if b.rows == 0 {
			break
		}
		rows, reindexed, last = rows+b.rows, reindexed+b.reindexed, b.last
	}
	log.Info("message content backfilled from raw; the freed pages stay in the file until a vacuum: "+config.VacuumStep(),
		"rows", rows, "reindexed", reindexed, "duration", time.Since(start).Round(time.Millisecond))
	return nil
}

// batch is one backfill transaction's outcome.
type batch struct {
	rows, reindexed int
	last            int64 // last rowid covered
}

// backfillContentBatch rewrites up to backfillBatch rows after rowid after in
// one transaction.
func backfillContentBatch(ctx context.Context, db *sql.DB, after int64) (batch, error) {
	type row struct {
		rowid                    int64
		team, conversation, text string
		threadTS, blocks, raw    sql.NullString
		deleted                  int
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return batch{}, err
	}
	defer func() { _ = tx.Rollback() }()
	// The batch is read in full before the updates: one connection, one
	// statement at a time.
	rows, err := tx.QueryContext(ctx, `SELECT rowid, team_id, conversation_id, thread_ts, deleted, text, blocks, raw
		FROM messages WHERE rowid > ? ORDER BY rowid LIMIT ?`, after, backfillBatch)
	if err != nil {
		return batch{}, fmt.Errorf("read messages for backfill: %w", err)
	}
	var got []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.rowid, &r.team, &r.conversation, &r.threadTS, &r.deleted, &r.text, &r.blocks, &r.raw); err != nil {
			_ = rows.Close()
			return batch{}, fmt.Errorf("read messages for backfill: %w", err)
		}
		got = append(got, r)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return batch{}, fmt.Errorf("read messages for backfill: %w", err)
	}
	if len(got) == 0 {
		return batch{last: after}, nil
	}
	out := batch{rows: len(got), last: got[len(got)-1].rowid}
	now := time.Now().UnixMilli()
	for _, r := range got {
		if r.deleted == 1 {
			continue
		}
		raw := json.RawMessage(r.raw.String)
		c := normalize.Message(raw)
		c.Text = normalize.Text(r.text, json.RawMessage(r.blocks.String))
		reindex := c.Text != r.text || c.BotName != indexedBotLabel(raw)
		if _, err := tx.ExecContext(ctx, `UPDATE messages SET text = ?, bot_name = ?, attachments = ?, raw = '{}', blocks = NULL,
			revision = revision + ? WHERE rowid = ?`, c.Text, c.BotName, nullableJSON(normalize.AttachmentsJSON(c.Attachments)),
			boolInt(reindex), r.rowid); err != nil {
			return batch{}, fmt.Errorf("backfill message content: %w", err)
		}
		if !reindex {
			continue
		}
		out.reindexed++
		var ts string
		if err := tx.QueryRowContext(ctx, "SELECT ts FROM messages WHERE rowid = ?", r.rowid).Scan(&ts); err != nil {
			return batch{}, fmt.Errorf("backfill message content: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO pending_changes (team_id, conversation_id, thread_ts, ts, op, enqueued_at)
			VALUES (?, ?, ?, ?, ?, ?)`, r.team, r.conversation, nullable(r.threadTS.String), ts, string(OpEdit), now); err != nil {
			return batch{}, fmt.Errorf("queue reindex: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO backfill_progress (name, last_rowid) VALUES (?, ?)
		ON CONFLICT (name) DO UPDATE SET last_rowid = excluded.last_rowid`, backfillContent, out.last); err != nil {
		return batch{}, fmt.Errorf("record backfill progress: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return batch{}, fmt.Errorf("commit backfill batch: %w", err)
	}
	return out, nil
}

// indexedBotLabel is the bot label the index rendered from raw before 0011
// (username, else bot profile name, else bot id); a different bot_name
// re-chunks the row.
func indexedBotLabel(raw json.RawMessage) string {
	var m struct {
		Username   string `json:"username"`
		BotID      string `json:"bot_id"`
		BotProfile struct {
			Name string `json:"name"`
		} `json:"bot_profile"`
	}
	_ = json.Unmarshal(raw, &m)
	for _, v := range []string{m.Username, m.BotProfile.Name, m.BotID} {
		if v = strings.TrimSpace(v); v != "" {
			return v
		}
	}
	return ""
}
