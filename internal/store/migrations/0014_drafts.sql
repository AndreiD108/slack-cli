CREATE TABLE drafts (
    team_id TEXT NOT NULL,
    user_id TEXT NOT NULL,
    id TEXT NOT NULL,
    version TEXT NOT NULL,
    observed_at INTEGER NOT NULL,
    present INTEGER NOT NULL,
    deleted INTEGER NOT NULL,
    sent INTEGER NOT NULL,
    data TEXT NOT NULL,
    files TEXT NOT NULL,
    PRIMARY KEY (team_id, user_id, id)
);
CREATE INDEX drafts_active ON drafts(team_id, user_id, version DESC, id) WHERE present = 1 AND deleted = 0 AND sent = 0;
CREATE TABLE draft_refreshes (
    team_id TEXT NOT NULL,
    user_id TEXT NOT NULL,
    state TEXT NOT NULL,
    started_at INTEGER NOT NULL DEFAULT 0,
    listed_at INTEGER NOT NULL DEFAULT 0,
    completed_at INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (team_id, user_id)
);
ALTER TABLE attempts ADD COLUMN uploads TEXT NOT NULL DEFAULT '[]';
