CREATE INDEX messages_enumerate ON messages(team_id, ts DESC, conversation_id DESC) WHERE deleted = 0;
CREATE INDEX messages_author_enumerate ON messages(team_id, user_id, ts DESC, conversation_id DESC) WHERE deleted = 0;
