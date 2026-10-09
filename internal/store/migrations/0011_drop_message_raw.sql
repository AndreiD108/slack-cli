-- Runs after the Go step backfillMessageContent has covered every row (text
-- with the blocks folded in, bot_name, attachments; raw and blocks cleared
-- on the way). The freed pages stay in the file until `slack-cli vacuum`.
DROP TABLE backfill_progress;
ALTER TABLE messages DROP COLUMN raw;
ALTER TABLE messages DROP COLUMN blocks;
