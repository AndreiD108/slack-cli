-- from_ts: the Slack timestamp reconciliation pages forward from; NULL for team-wide scopes.
ALTER TABLE gaps ADD COLUMN from_ts TEXT;

-- Thread parents with replies, for finding conversations with replies left to fetch.
CREATE INDEX messages_thread_parents ON messages (team_id, conversation_id) WHERE thread_ts = ts AND reply_count > 0 AND deleted = 0;
