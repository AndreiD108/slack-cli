-- purged_through: the highest journal sequence an age purge deleted for the
-- scope. Positions at or below it stay valid after their row is gone, and the
-- head never moves back below it.
ALTER TABLE journal_scopes ADD COLUMN purged_through INTEGER NOT NULL DEFAULT 0;
-- purged_recorded_at: the newest recorded_at (Unix ms) when an age purge ran,
-- so recording times stay monotonic after the purge deletes the newest rows.
ALTER TABLE journal_scopes ADD COLUMN purged_recorded_at INTEGER NOT NULL DEFAULT 0;
