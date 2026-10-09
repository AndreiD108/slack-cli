-- Search index, written only by internal/index. A thread chunk's
-- container_key is the thread ts; a timeline chunk's is its seed message's
-- ts (the message that started it, not the earliest one growth pulled in).
-- The id stays with (container, key, ordinal) across re-chunks.
CREATE TABLE chunks (
	id                INTEGER PRIMARY KEY AUTOINCREMENT,
	team_id           TEXT NOT NULL,
	conversation_id   TEXT NOT NULL,
	container         TEXT NOT NULL CHECK (container IN ('thread', 'timeline')),
	container_key     TEXT NOT NULL,
	ordinal           INTEGER NOT NULL,
	conversation_kind TEXT NOT NULL CHECK (conversation_kind IN ('channel', 'private', 'dm', 'group_dm')),
	tier              TEXT NOT NULL CHECK (tier IN ('joined', 'unjoined')),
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

-- Each member message's revision when the chunk was built: a chunk is
-- current only while every member still has that revision.
CREATE TABLE chunk_messages (
	chunk_id        INTEGER NOT NULL REFERENCES chunks (id) ON DELETE CASCADE,
	team_id         TEXT NOT NULL,
	conversation_id TEXT NOT NULL,
	ts              TEXT NOT NULL,
	revision        INTEGER NOT NULL,
	PRIMARY KEY (chunk_id, ts)
) STRICT;
CREATE INDEX chunk_messages_ts ON chunk_messages (team_id, conversation_id, ts);

-- One full-text index per tier; bm25 statistics stay per table.
CREATE VIRTUAL TABLE chunks_fts_joined USING fts5 (text, content = 'chunks', content_rowid = 'id');
CREATE VIRTUAL TABLE chunks_fts_unjoined USING fts5 (text, content = 'chunks', content_rowid = 'id');

CREATE TRIGGER chunks_fts_insert AFTER INSERT ON chunks BEGIN
	INSERT INTO chunks_fts_joined (rowid, text) SELECT new.id, new.text WHERE new.tier = 'joined';
	INSERT INTO chunks_fts_unjoined (rowid, text) SELECT new.id, new.text WHERE new.tier = 'unjoined';
END;

CREATE TRIGGER chunks_fts_delete AFTER DELETE ON chunks BEGIN
	INSERT INTO chunks_fts_joined (chunks_fts_joined, rowid, text)
		SELECT 'delete', old.id, old.text WHERE old.tier = 'joined';
	INSERT INTO chunks_fts_unjoined (chunks_fts_unjoined, rowid, text)
		SELECT 'delete', old.id, old.text WHERE old.tier = 'unjoined';
END;

CREATE TRIGGER chunks_fts_update AFTER UPDATE OF text, tier ON chunks
WHEN old.text IS NOT new.text OR old.tier IS NOT new.tier BEGIN
	INSERT INTO chunks_fts_joined (chunks_fts_joined, rowid, text)
		SELECT 'delete', old.id, old.text WHERE old.tier = 'joined';
	INSERT INTO chunks_fts_unjoined (chunks_fts_unjoined, rowid, text)
		SELECT 'delete', old.id, old.text WHERE old.tier = 'unjoined';
	INSERT INTO chunks_fts_joined (rowid, text) SELECT new.id, new.text WHERE new.tier = 'joined';
	INSERT INTO chunks_fts_unjoined (rowid, text) SELECT new.id, new.text WHERE new.tier = 'unjoined';
END;

-- Re-embed work for the vector addon, oldest first. add carries the hash
-- (an unchanged hash reuses its vector); remove names the chunk id only;
-- reset drops every vector in scope (team_id, or every team when NULL) and
-- re-adds every current chunk.
CREATE TABLE embed_backlog (
	id          INTEGER PRIMARY KEY AUTOINCREMENT,
	team_id     TEXT,
	chunk_id    INTEGER,
	hash        TEXT,
	op          TEXT NOT NULL CHECK (op IN ('add', 'remove', 'reset')),
	enqueued_at INTEGER NOT NULL,
	CHECK ((op = 'reset') = (chunk_id IS NULL)),
	CHECK ((op = 'add') = (hash IS NOT NULL))
) STRICT;

-- The chunker version each team's chunks were built with.
CREATE TABLE chunker_versions (
	team_id TEXT PRIMARY KEY,
	version INTEGER NOT NULL
) STRICT;

-- Users whose names a chunk's text renders (authors and mentions, known
-- or not): a user change re-chunks exactly these chunks' containers.
CREATE TABLE chunk_users (
	chunk_id INTEGER NOT NULL REFERENCES chunks (id) ON DELETE CASCADE,
	team_id  TEXT NOT NULL,
	user_id  TEXT NOT NULL,
	PRIMARY KEY (chunk_id, user_id)
) STRICT;
CREATE INDEX chunk_users_user ON chunk_users (team_id, user_id);

-- pending_changes gains the user op: a user's names changed, so every chunk
-- rendering them is stale. Its conversation_id is ''.
CREATE TABLE pending_changes_next (
	id              INTEGER PRIMARY KEY AUTOINCREMENT,
	team_id         TEXT NOT NULL,
	conversation_id TEXT NOT NULL,
	thread_ts       TEXT,
	ts              TEXT,
	user_id         TEXT,
	op              TEXT NOT NULL CHECK (op IN ('insert', 'edit', 'delete', 'tier', 'rebuild', 'user')),
	enqueued_at     INTEGER NOT NULL,
	CHECK ((op = 'user') = (user_id IS NOT NULL))
) STRICT;
INSERT INTO pending_changes_next (id, team_id, conversation_id, thread_ts, ts, op, enqueued_at)
	SELECT id, team_id, conversation_id, thread_ts, ts, op, enqueued_at FROM pending_changes;
DROP TABLE pending_changes;
ALTER TABLE pending_changes_next RENAME TO pending_changes;
CREATE INDEX pending_changes_conversation ON pending_changes (team_id, conversation_id);
