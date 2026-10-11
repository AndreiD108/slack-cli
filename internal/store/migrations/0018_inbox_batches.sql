ALTER TABLE inboxes ADD COLUMN selection_revision INTEGER NOT NULL DEFAULT 1;
ALTER TABLE inboxes ADD COLUMN ack_generation TEXT NOT NULL DEFAULT '';
ALTER TABLE inboxes ADD COLUMN pending_json TEXT;

CREATE TABLE inbox_acknowledgements (
    team_id TEXT NOT NULL,
    user_id TEXT NOT NULL,
    name TEXT NOT NULL,
    generation TEXT NOT NULL,
    ack_generation TEXT NOT NULL,
    token TEXT NOT NULL,
    PRIMARY KEY (team_id, user_id, name, token),
    FOREIGN KEY (team_id, user_id, name) REFERENCES inboxes(team_id, user_id, name) ON DELETE CASCADE
) STRICT;
