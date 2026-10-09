-- Monitoring: conversations that are nearly all bot output go to a third,
-- keyword-only search tier. monitoring is the login's override (auto lets
-- the rule decide); monitoring_auto is the rule's latest result, written by
-- the search index when it works the conversation.
ALTER TABLE conversations ADD COLUMN monitoring TEXT NOT NULL DEFAULT 'auto' CHECK (monitoring IN ('auto', 'on', 'off'));
ALTER TABLE conversations ADD COLUMN monitoring_auto INTEGER NOT NULL DEFAULT 0 CHECK (monitoring_auto IN (0, 1));

-- bot_post: a bot's message carrying no quote, link, or app attachment; the
-- messages the monitoring rule counts. Backfilled from raw with the
-- attachment kind rules of the summarizer at this version (quote
-- is_msg_unfurl; app is_app_unfurl or app_id; link service_name or
-- original_url; the rest are cards).
ALTER TABLE messages ADD COLUMN bot_post INTEGER NOT NULL DEFAULT 0 CHECK (bot_post IN (0, 1));
UPDATE messages SET bot_post = 1 WHERE deleted = 0
	AND (json_extract(raw, '$.bot_id') IS NOT NULL OR subtype IS 'bot_message')
	AND NOT EXISTS (SELECT 1 FROM json_each(raw, '$.attachments') a
		WHERE json_extract(a.value, '$.is_msg_unfurl') = 1 OR json_extract(a.value, '$.is_app_unfurl') = 1
			OR COALESCE(json_extract(a.value, '$.app_id'), '') <> ''
			OR COALESCE(json_extract(a.value, '$.service_name'), '') <> ''
			OR COALESCE(json_extract(a.value, '$.original_url'), '') <> '');
CREATE INDEX messages_bot_post ON messages (team_id, conversation_id, bot_post) WHERE deleted = 0;

-- The chunk tables gain the monitoring tier; the CHECK names the tiers, so
-- the table is rebuilt. Chunker version 2 rebuilds every chunk anyway, so
-- nothing is copied.
DROP TRIGGER chunks_fts_insert;
DROP TRIGGER chunks_fts_delete;
DROP TRIGGER chunks_fts_update;
DROP TABLE chunks_fts_joined;
DROP TABLE chunks_fts_unjoined;
DROP TABLE chunk_users;
DROP TABLE chunk_messages;
DROP TABLE chunks;
DELETE FROM chunker_versions;
DELETE FROM embed_backlog;

CREATE TABLE chunks (
	id                INTEGER PRIMARY KEY AUTOINCREMENT,
	team_id           TEXT NOT NULL,
	conversation_id   TEXT NOT NULL,
	container         TEXT NOT NULL CHECK (container IN ('thread', 'timeline')),
	container_key     TEXT NOT NULL,
	ordinal           INTEGER NOT NULL,
	conversation_kind TEXT NOT NULL CHECK (conversation_kind IN ('channel', 'private', 'dm', 'group_dm')),
	tier              TEXT NOT NULL CHECK (tier IN ('joined', 'unjoined', 'monitoring')),
	thread_ts         TEXT,
	ts_min            TEXT NOT NULL,
	ts_max            TEXT NOT NULL,
	author_ids        TEXT NOT NULL DEFAULT '[]', -- JSON array of user ids
	text              TEXT NOT NULL,
	token_count       INTEGER NOT NULL,
	hash              TEXT NOT NULL, -- BLAKE3-256 of text, hex
	UNIQUE (team_id, conversation_id, container, container_key, ordinal)
) STRICT;
CREATE INDEX chunks_time ON chunks (team_id, ts_min, ts_max);

CREATE TABLE chunk_messages (
	chunk_id        INTEGER NOT NULL REFERENCES chunks (id) ON DELETE CASCADE,
	team_id         TEXT NOT NULL,
	conversation_id TEXT NOT NULL,
	ts              TEXT NOT NULL,
	revision        INTEGER NOT NULL,
	PRIMARY KEY (chunk_id, ts)
) STRICT;
CREATE INDEX chunk_messages_ts ON chunk_messages (team_id, conversation_id, ts);

CREATE TABLE chunk_users (
	chunk_id INTEGER NOT NULL REFERENCES chunks (id) ON DELETE CASCADE,
	team_id  TEXT NOT NULL,
	user_id  TEXT NOT NULL,
	PRIMARY KEY (chunk_id, user_id)
) STRICT;
CREATE INDEX chunk_users_user ON chunk_users (team_id, user_id);

-- One full-text index per tier; bm25 statistics stay per table.
CREATE VIRTUAL TABLE chunks_fts_joined USING fts5 (text, content = 'chunks', content_rowid = 'id');
CREATE VIRTUAL TABLE chunks_fts_unjoined USING fts5 (text, content = 'chunks', content_rowid = 'id');
CREATE VIRTUAL TABLE chunks_fts_monitoring USING fts5 (text, content = 'chunks', content_rowid = 'id');

CREATE TRIGGER chunks_fts_insert AFTER INSERT ON chunks BEGIN
	INSERT INTO chunks_fts_joined (rowid, text) SELECT new.id, new.text WHERE new.tier = 'joined';
	INSERT INTO chunks_fts_unjoined (rowid, text) SELECT new.id, new.text WHERE new.tier = 'unjoined';
	INSERT INTO chunks_fts_monitoring (rowid, text) SELECT new.id, new.text WHERE new.tier = 'monitoring';
END;

CREATE TRIGGER chunks_fts_delete AFTER DELETE ON chunks BEGIN
	INSERT INTO chunks_fts_joined (chunks_fts_joined, rowid, text)
		SELECT 'delete', old.id, old.text WHERE old.tier = 'joined';
	INSERT INTO chunks_fts_unjoined (chunks_fts_unjoined, rowid, text)
		SELECT 'delete', old.id, old.text WHERE old.tier = 'unjoined';
	INSERT INTO chunks_fts_monitoring (chunks_fts_monitoring, rowid, text)
		SELECT 'delete', old.id, old.text WHERE old.tier = 'monitoring';
END;

CREATE TRIGGER chunks_fts_update AFTER UPDATE OF text, tier ON chunks
WHEN old.text IS NOT new.text OR old.tier IS NOT new.tier BEGIN
	INSERT INTO chunks_fts_joined (chunks_fts_joined, rowid, text)
		SELECT 'delete', old.id, old.text WHERE old.tier = 'joined';
	INSERT INTO chunks_fts_unjoined (chunks_fts_unjoined, rowid, text)
		SELECT 'delete', old.id, old.text WHERE old.tier = 'unjoined';
	INSERT INTO chunks_fts_monitoring (chunks_fts_monitoring, rowid, text)
		SELECT 'delete', old.id, old.text WHERE old.tier = 'monitoring';
	INSERT INTO chunks_fts_joined (rowid, text) SELECT new.id, new.text WHERE new.tier = 'joined';
	INSERT INTO chunks_fts_unjoined (rowid, text) SELECT new.id, new.text WHERE new.tier = 'unjoined';
	INSERT INTO chunks_fts_monitoring (rowid, text) SELECT new.id, new.text WHERE new.tier = 'monitoring';
END;
