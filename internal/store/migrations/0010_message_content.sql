-- Message content columns, replacing raw and blocks: bot_name is a bot's
-- display name (bot profile name, else username), attachments the JSON array
-- of attachment summaries (wire.Attachment) or NULL. Migration 0011 fills
-- them from raw in batches; backfill_progress is its resume point and goes
-- with it.
ALTER TABLE messages ADD COLUMN bot_name TEXT NOT NULL DEFAULT '';
ALTER TABLE messages ADD COLUMN attachments TEXT;
CREATE TABLE backfill_progress (
	name       TEXT PRIMARY KEY,
	last_rowid INTEGER NOT NULL
) STRICT;
