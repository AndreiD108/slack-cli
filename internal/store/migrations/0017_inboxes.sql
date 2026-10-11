CREATE TABLE inboxes (
    team_id TEXT NOT NULL,
    user_id TEXT NOT NULL,
    epoch TEXT NOT NULL,
    name TEXT NOT NULL,
    generation TEXT NOT NULL,
    acknowledged_sequence INTEGER NOT NULL CHECK (acknowledged_sequence >= 0),
    start_sequence INTEGER NOT NULL CHECK (start_sequence >= 0),
    start_json TEXT NOT NULL,
    event_types TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    last_collected_at INTEGER,
    last_acknowledged_at INTEGER,
    delivery_mode TEXT NOT NULL DEFAULT 'manual',
    delivery_state TEXT NOT NULL DEFAULT 'idle',
    PRIMARY KEY (team_id, user_id, name)
) STRICT;
