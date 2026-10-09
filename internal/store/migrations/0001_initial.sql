-- Every table carries team_id: purge deletes a team from every table that has it.
-- Slack timestamps ("1712345678.123456") are TEXT and compare as text.
-- Local times (*_at) are unix milliseconds.

CREATE TABLE workspaces (
	team_id    TEXT PRIMARY KEY,
	host       TEXT NOT NULL,
	name       TEXT NOT NULL DEFAULT '',
	updated_at INTEGER NOT NULL
) STRICT;

-- One user per workspace: memberships, coverage, and personal state are team-keyed.
CREATE TABLE login_bindings (
	team_id    TEXT PRIMARY KEY REFERENCES workspaces (team_id),
	login      TEXT NOT NULL,
	user_id    TEXT NOT NULL,
	generation INTEGER NOT NULL,
	bound_at   INTEGER NOT NULL
) STRICT;

CREATE TABLE conversations (
	team_id       TEXT NOT NULL REFERENCES workspaces (team_id),
	id            TEXT NOT NULL,
	kind          TEXT NOT NULL CHECK (kind IN ('channel', 'private', 'dm', 'group_dm')),
	name          TEXT NOT NULL DEFAULT '',
	topic         TEXT NOT NULL DEFAULT '',
	purpose       TEXT NOT NULL DEFAULT '',
	dm_user_id    TEXT,
	joined        INTEGER NOT NULL DEFAULT 0 CHECK (joined IN (0, 1)),
	archived      INTEGER NOT NULL DEFAULT 0 CHECK (archived IN (0, 1)),
	is_ext_shared INTEGER NOT NULL DEFAULT 0 CHECK (is_ext_shared IN (0, 1)),
	created       INTEGER NOT NULL DEFAULT 0,
	raw           TEXT NOT NULL DEFAULT '{}',
	updated_at    INTEGER NOT NULL,
	PRIMARY KEY (team_id, id)
) STRICT;
CREATE INDEX conversations_name ON conversations (team_id, name);
CREATE INDEX conversations_dm_user ON conversations (team_id, dm_user_id) WHERE dm_user_id IS NOT NULL;

CREATE TABLE conversation_members (
	team_id         TEXT NOT NULL,
	conversation_id TEXT NOT NULL,
	user_id         TEXT NOT NULL,
	PRIMARY KEY (team_id, conversation_id, user_id),
	FOREIGN KEY (team_id, conversation_id) REFERENCES conversations (team_id, id) ON DELETE CASCADE
) STRICT;
CREATE INDEX conversation_members_user ON conversation_members (team_id, user_id);

CREATE TABLE users (
	team_id      TEXT NOT NULL REFERENCES workspaces (team_id),
	id           TEXT NOT NULL,
	name         TEXT NOT NULL DEFAULT '',
	real_name    TEXT NOT NULL DEFAULT '',
	display_name TEXT NOT NULL DEFAULT '',
	deleted      INTEGER NOT NULL DEFAULT 0 CHECK (deleted IN (0, 1)),
	is_bot       INTEGER NOT NULL DEFAULT 0 CHECK (is_bot IN (0, 1)),
	raw          TEXT NOT NULL DEFAULT '{}',
	updated_at   INTEGER NOT NULL,
	PRIMARY KEY (team_id, id)
) STRICT;
CREATE INDEX users_name ON users (team_id, name);

-- revision: store-assigned, +1 on every write to the row.
CREATE TABLE messages (
	team_id         TEXT NOT NULL,
	conversation_id TEXT NOT NULL,
	ts              TEXT NOT NULL,
	thread_ts       TEXT,
	user_id         TEXT,
	subtype         TEXT,
	text            TEXT NOT NULL DEFAULT '',
	blocks          TEXT,
	files           TEXT,
	edited_ts       TEXT,
	deleted         INTEGER NOT NULL DEFAULT 0 CHECK (deleted IN (0, 1)),
	reply_count     INTEGER NOT NULL DEFAULT 0,
	latest_reply    TEXT,
	raw             TEXT NOT NULL DEFAULT '{}',
	revision        INTEGER NOT NULL,
	updated_at      INTEGER NOT NULL,
	PRIMARY KEY (team_id, conversation_id, ts),
	FOREIGN KEY (team_id, conversation_id) REFERENCES conversations (team_id, id)
) STRICT;
CREATE INDEX messages_thread ON messages (team_id, conversation_id, thread_ts, ts) WHERE thread_ts IS NOT NULL;
CREATE INDEX messages_author ON messages (team_id, user_id, ts);

CREATE TABLE reactions (
	team_id         TEXT NOT NULL,
	conversation_id TEXT NOT NULL,
	ts              TEXT NOT NULL,
	name            TEXT NOT NULL,
	user_id         TEXT NOT NULL,
	PRIMARY KEY (team_id, conversation_id, ts, name, user_id),
	FOREIGN KEY (team_id, conversation_id, ts) REFERENCES messages (team_id, conversation_id, ts) ON DELETE CASCADE
) STRICT;

-- One file can be shared into several messages: one row per message.
CREATE TABLE files (
	team_id         TEXT NOT NULL,
	conversation_id TEXT NOT NULL,
	ts              TEXT NOT NULL,
	id              TEXT NOT NULL,
	name            TEXT NOT NULL DEFAULT '',
	title           TEXT NOT NULL DEFAULT '',
	mimetype        TEXT NOT NULL DEFAULT '',
	size            INTEGER NOT NULL DEFAULT 0,
	url_private     TEXT NOT NULL DEFAULT '',
	permalink       TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (team_id, conversation_id, ts, id),
	FOREIGN KEY (team_id, conversation_id, ts) REFERENCES messages (team_id, conversation_id, ts) ON DELETE CASCADE
) STRICT;
CREATE INDEX files_id ON files (team_id, id);

-- No stored tier: store.TierOf derives it from conversations.kind and joined.
CREATE TABLE coverage (
	team_id            TEXT NOT NULL,
	conversation_id    TEXT NOT NULL,
	oldest_ts          TEXT,
	newest_ts          TEXT,
	history_exhausted  INTEGER NOT NULL DEFAULT 0 CHECK (history_exhausted IN (0, 1)),
	state              TEXT NOT NULL CHECK (state IN ('current', 'hydrating', 'stale', 'gap', 'partial')),
	reason             TEXT,
	last_reconciled_at INTEGER,
	last_rescan_at     INTEGER,
	gap_before_from    TEXT,
	gap_before_to      TEXT,
	updated_at         INTEGER NOT NULL,
	PRIMARY KEY (team_id, conversation_id),
	FOREIGN KEY (team_id, conversation_id) REFERENCES conversations (team_id, id),
	CHECK ((gap_before_from IS NULL) = (gap_before_to IS NULL))
) STRICT;
CREATE INDEX coverage_state ON coverage (team_id, state);

-- conversation_id '' is a team-wide checkpoint.
CREATE TABLE checkpoints (
	team_id         TEXT NOT NULL REFERENCES workspaces (team_id),
	conversation_id TEXT NOT NULL,
	kind            TEXT NOT NULL,
	cursor          TEXT NOT NULL,
	updated_at      INTEGER NOT NULL,
	PRIMARY KEY (team_id, conversation_id, kind)
) STRICT;

CREATE TABLE gaps (
	id        INTEGER PRIMARY KEY,
	team_id   TEXT NOT NULL REFERENCES workspaces (team_id),
	scope     TEXT NOT NULL,
	reason    TEXT NOT NULL,
	opened_at INTEGER NOT NULL,
	closed_at INTEGER
) STRICT;
CREATE INDEX gaps_open ON gaps (team_id, scope) WHERE closed_at IS NULL;

-- Durable change queue; one consumer (the search index) drains it.
CREATE TABLE pending_changes (
	id              INTEGER PRIMARY KEY AUTOINCREMENT,
	team_id         TEXT NOT NULL,
	conversation_id TEXT NOT NULL,
	thread_ts       TEXT,
	ts              TEXT,
	op              TEXT NOT NULL CHECK (op IN ('insert', 'edit', 'delete', 'tier', 'rebuild')),
	enqueued_at     INTEGER NOT NULL
) STRICT;
