-- stepped_at: when a history unit last committed a step for the
-- conversation (unix ns); the history planner orders each ring by it so the
-- rotation survives re-plans and restarts.
ALTER TABLE coverage ADD COLUMN stepped_at INTEGER;
