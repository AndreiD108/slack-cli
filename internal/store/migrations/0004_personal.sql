-- The login's own organization resources. Slack's Later list holds saved
-- messages and reminders alike: item_type is message (item_id = conversation,
-- ts = message) or reminder (item_id = Slack's id, ts = '').
CREATE TABLE saved_items (
	team_id        TEXT NOT NULL,
	item_type      TEXT NOT NULL,
	item_id        TEXT NOT NULL,
	ts             TEXT NOT NULL DEFAULT '',
	state          TEXT NOT NULL,
	todo_state     TEXT NOT NULL DEFAULT '',
	is_archived    INTEGER NOT NULL DEFAULT 0,
	text           TEXT NOT NULL DEFAULT '',
	date_created   INTEGER NOT NULL DEFAULT 0,
	date_due       INTEGER NOT NULL DEFAULT 0,
	date_completed INTEGER NOT NULL DEFAULT 0,
	date_updated   INTEGER NOT NULL DEFAULT 0,
	raw            TEXT,
	PRIMARY KEY (team_id, item_type, item_id, ts)
);

-- Deleted Later items: an event for the item with date_updated at or below
-- the fence is late and must not bring it back.
CREATE TABLE saved_deleted (
	team_id      TEXT NOT NULL,
	item_type    TEXT NOT NULL,
	item_id      TEXT NOT NULL,
	ts           TEXT NOT NULL DEFAULT '',
	date_updated INTEGER NOT NULL,
	deleted_at   INTEGER NOT NULL,
	PRIMARY KEY (team_id, item_type, item_id, ts)
);

-- Sections deleted locally; a late event for one does not bring it back.
CREATE TABLE sections_deleted (
	team_id    TEXT NOT NULL,
	id         TEXT NOT NULL,
	deleted_at INTEGER NOT NULL,
	PRIMARY KEY (team_id, id)
);

-- When an event or write last changed each resource (saved, read_markers,
-- sections), Unix ms; a refresh that began earlier must not commit.
CREATE TABLE personal_changes (
	team_id    TEXT NOT NULL,
	resource   TEXT NOT NULL,
	changed_at INTEGER NOT NULL,
	PRIMARY KEY (team_id, resource)
);

-- Read markers: thread_ts '' is the conversation's own marker.
CREATE TABLE read_markers (
	team_id         TEXT NOT NULL,
	conversation_id TEXT NOT NULL,
	thread_ts       TEXT NOT NULL DEFAULT '',
	last_read       TEXT NOT NULL,
	updated_at      INTEGER NOT NULL,
	PRIMARY KEY (team_id, conversation_id, thread_ts)
);

-- Sidebar sections; order follows next_id links. truncated: Slack's first
-- page of a section's channels did not hold them all.
CREATE TABLE sections (
	team_id       TEXT NOT NULL,
	id            TEXT NOT NULL,
	name          TEXT NOT NULL DEFAULT '',
	type          TEXT NOT NULL,
	emoji         TEXT NOT NULL DEFAULT '',
	next_id       TEXT NOT NULL DEFAULT '',
	truncated     INTEGER NOT NULL DEFAULT 0,
	last_updated  INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (team_id, id)
);

CREATE TABLE section_channels (
	team_id         TEXT NOT NULL,
	section_id      TEXT NOT NULL,
	conversation_id TEXT NOT NULL,
	PRIMARY KEY (team_id, section_id, conversation_id)
);
