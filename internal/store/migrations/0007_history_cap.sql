-- history_capped: the history pass stopped at the login's history floor,
-- not because Slack ran out; oldest_ts is then the floor. A raised floor
-- re-opens the pass (coverage.Reopen).
ALTER TABLE coverage ADD COLUMN history_capped INTEGER NOT NULL DEFAULT 0 CHECK (history_capped IN (0, 1));
