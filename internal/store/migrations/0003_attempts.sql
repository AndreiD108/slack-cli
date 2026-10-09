-- One row per remote mutation attempt, reserved before Slack is contacted.
-- target, slack, and outcome are JSON; outcome is the stored reply or error.
-- local holds the local-store events a confirmed write could not apply yet.
CREATE TABLE attempts (
	id         TEXT PRIMARY KEY,
	team_id    TEXT NOT NULL,
	login      TEXT NOT NULL,
	operation  TEXT NOT NULL,
	target     TEXT NOT NULL,
	state      TEXT NOT NULL CHECK (state IN ('reserved', 'sent', 'confirmed', 'failed', 'uncertain')),
	slack      TEXT,
	outcome    TEXT,
	local      TEXT,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);

CREATE INDEX attempts_open ON attempts (state) WHERE state IN ('reserved', 'sent');
CREATE INDEX attempts_team ON attempts (team_id);
