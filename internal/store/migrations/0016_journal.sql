CREATE TABLE journal_scopes (
    team_id TEXT PRIMARY KEY,
    user_id TEXT NOT NULL,
    epoch TEXT NOT NULL,
    started_at INTEGER NOT NULL
) STRICT;
INSERT INTO journal_scopes (team_id, user_id, epoch, started_at)
    SELECT team_id, user_id, lower(hex(randomblob(16))), CAST(unixepoch('subsec') * 1000 AS INTEGER)
    FROM login_bindings;

CREATE TABLE change_journal (
    sequence INTEGER PRIMARY KEY AUTOINCREMENT,
    team_id TEXT NOT NULL,
    user_id TEXT NOT NULL,
    recorded_at INTEGER NOT NULL,
    event_type TEXT NOT NULL CHECK (event_type IN
        ('message_created', 'message_edited', 'message_deleted', 'reaction_added', 'reaction_removed')),
    conversation_id TEXT NOT NULL,
    ts TEXT NOT NULL,
    thread_ts TEXT NOT NULL,
    author_id TEXT NOT NULL,
    reaction TEXT NOT NULL,
    actor_id TEXT NOT NULL
) STRICT;
CREATE INDEX journal_scope_sequence ON change_journal (team_id, user_id, sequence);
CREATE INDEX journal_scope_time ON change_journal (team_id, user_id, recorded_at, sequence);
