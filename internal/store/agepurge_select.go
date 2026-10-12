package store

import "fmt"

// Cutoffs are an age purge's Slack timestamps: messages older than their
// conversation's cutoff go. "" keeps every message of that kind.
type Cutoffs struct {
	Member   string // DMs, group DMs, private channels, and joined public channels
	Unjoined string // public channels the member is not in
	// UnjoinedAll deletes every message of unjoined public channels, threads
	// included; Unjoined is ignored then.
	UnjoinedAll bool
}

// selectPurge fills temp.purge_cutoffs with each conversation's cutoff and
// temp.purge_victims with the messages to delete. A message older than its
// cutoff stays when its thread has a message, or its parent a latest reply,
// at or after the cutoff: a thread is kept whole.
func selectPurge(t *TeamTx, c Cutoffs) error {
	for _, q := range []string{
		"DROP TABLE IF EXISTS temp.purge_cutoffs",
		"DROP TABLE IF EXISTS temp.purge_victims",
		`CREATE TEMP TABLE purge_cutoffs (conversation_id TEXT PRIMARY KEY, cutoff TEXT NOT NULL,
			everything INTEGER NOT NULL) WITHOUT ROWID`,
		`CREATE TEMP TABLE purge_victims (conversation_id TEXT NOT NULL, ts TEXT NOT NULL,
			PRIMARY KEY (conversation_id, ts)) WITHOUT ROWID`,
	} {
		if _, err := t.exec(q); err != nil {
			return fmt.Errorf("age purge: %w", err)
		}
	}
	// The unjoined predicate is UnjoinedPublic's.
	if _, err := t.exec(`INSERT INTO temp.purge_cutoffs (conversation_id, cutoff, everything)
		SELECT id, cutoff, everything FROM (SELECT id,
			CASE WHEN kind = ? AND joined = 0 THEN ? ELSE ? END AS cutoff,
			CASE WHEN kind = ? AND joined = 0 THEN ? ELSE 0 END AS everything
			FROM conversations WHERE team_id = ?)
		WHERE everything = 1 OR cutoff <> ''`,
		string(KindChannel), c.Unjoined, c.Member, string(KindChannel), c.UnjoinedAll, t.team); err != nil {
		return fmt.Errorf("age purge cutoffs: %w", err)
	}
	if _, err := t.exec(`INSERT INTO temp.purge_victims (conversation_id, ts)
		SELECT m.conversation_id, m.ts FROM messages m JOIN temp.purge_cutoffs p ON p.conversation_id = m.conversation_id
		WHERE m.team_id = ? AND (p.everything = 1 OR (m.ts < p.cutoff
			AND NOT EXISTS (SELECT 1 FROM messages r WHERE r.team_id = m.team_id AND r.conversation_id = m.conversation_id
				AND r.thread_ts = COALESCE(m.thread_ts, m.ts) AND r.ts >= p.cutoff)
			AND NOT EXISTS (SELECT 1 FROM messages a WHERE a.team_id = m.team_id AND a.conversation_id = m.conversation_id
				AND a.ts = COALESCE(m.thread_ts, m.ts) AND a.latest_reply >= p.cutoff)))`, t.team); err != nil {
		return fmt.Errorf("age purge selection: %w", err)
	}
	return nil
}

// threadsKept counts the threads with a message older than its cutoff that
// stayed; run after the delete, every such message is in one.
func threadsKept(t *TeamTx) (int64, error) {
	var n int64
	err := t.queryRow(`SELECT COUNT(*) FROM (SELECT DISTINCT m.conversation_id, COALESCE(m.thread_ts, m.ts)
		FROM messages m JOIN temp.purge_cutoffs p ON p.conversation_id = m.conversation_id
		WHERE m.team_id = ? AND p.everything = 0 AND m.ts < p.cutoff)`, t.team).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("age purge threads kept: %w", err)
	}
	return n, nil
}

func dropPurgeTables(t *TeamTx) error {
	for _, q := range []string{"DROP TABLE IF EXISTS temp.purge_cutoffs", "DROP TABLE IF EXISTS temp.purge_victims"} {
		if _, err := t.exec(q); err != nil {
			return fmt.Errorf("age purge: %w", err)
		}
	}
	return nil
}
