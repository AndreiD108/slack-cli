-- repaired_at: when the repair pass after the outage this gap records
-- finished (the 5-day re-read, thread view, and search legs). NULL on a
-- closed disconnect gap means the repair is still owed.
ALTER TABLE gaps ADD COLUMN repaired_at INTEGER;
CREATE INDEX gaps_unrepaired ON gaps (team_id, id) WHERE closed_at IS NOT NULL AND repaired_at IS NULL;
