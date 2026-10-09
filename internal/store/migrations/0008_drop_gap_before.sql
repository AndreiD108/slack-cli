-- gap_before_from/gap_before_to recorded the downtime range a reconciliation
-- could only partly repair; it only ever widened, so a restart marked every
-- conversation forever. Closed gaps rows are the downtime record now. The
-- CHECK names the columns, so DROP COLUMN is refused: rebuild the table.
CREATE TABLE coverage_new (
	team_id            TEXT NOT NULL,
	conversation_id    TEXT NOT NULL,
	oldest_ts          TEXT,
	newest_ts          TEXT,
	history_exhausted  INTEGER NOT NULL DEFAULT 0 CHECK (history_exhausted IN (0, 1)),
	state              TEXT NOT NULL CHECK (state IN ('current', 'hydrating', 'stale', 'gap', 'partial')),
	reason             TEXT,
	last_reconciled_at INTEGER,
	last_rescan_at     INTEGER,
	updated_at         INTEGER NOT NULL,
	history_capped     INTEGER NOT NULL DEFAULT 0 CHECK (history_capped IN (0, 1)),
	PRIMARY KEY (team_id, conversation_id),
	FOREIGN KEY (team_id, conversation_id) REFERENCES conversations (team_id, id)
) STRICT;
INSERT INTO coverage_new (team_id, conversation_id, oldest_ts, newest_ts, history_exhausted, state, reason,
	last_reconciled_at, last_rescan_at, updated_at, history_capped)
	SELECT team_id, conversation_id, oldest_ts, newest_ts, history_exhausted, state, reason,
	last_reconciled_at, last_rescan_at, updated_at, history_capped FROM coverage;
DROP TABLE coverage;
ALTER TABLE coverage_new RENAME TO coverage;
CREATE INDEX coverage_state ON coverage (team_id, state);
