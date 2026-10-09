package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/AndreiD108/slack-cli/internal/coverage"
)

// ErrNotFound means the row a call names does not exist.
var ErrNotFound = errors.New("not in the store")

// Conversation is a channel, private channel, DM, or group DM.
type Conversation struct {
	ID        string
	Kind      Kind
	Name      string
	Topic     string
	Purpose   string
	DMUserID  string // the other member of a DM
	Joined    bool   // observed membership; stored only through SetMembership
	Archived  bool
	ExtShared bool
	Created   int64 // Slack's unix seconds
	Raw       json.RawMessage
}

// UpsertConversation stores Slack's view of a conversation. The joined flag
// goes through SetMembership; a new conversation starts unjoined with stale
// coverage, so its first observed membership is a flip. A kind change that
// moves the derived tier queues a tier change.
func (t *TeamTx) UpsertConversation(c Conversation) error {
	var oldKind Kind
	var joined int
	err := t.queryRow("SELECT kind, joined FROM conversations WHERE team_id = ? AND id = ?", t.team, c.ID).
		Scan(&oldKind, &joined)
	isNew := errors.Is(err, sql.ErrNoRows)
	if err != nil && !isNew {
		return fmt.Errorf("upsert conversation %s: %w", c.ID, err)
	}
	if _, err := t.exec(`INSERT INTO conversations (team_id, id, kind, name, topic, purpose, dm_user_id,
			archived, is_ext_shared, created, raw, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (team_id, id) DO UPDATE SET kind = excluded.kind, name = excluded.name,
			topic = excluded.topic, purpose = excluded.purpose, dm_user_id = excluded.dm_user_id,
			archived = excluded.archived, is_ext_shared = excluded.is_ext_shared, created = excluded.created,
			raw = excluded.raw, updated_at = excluded.updated_at`,
		t.team, c.ID, string(c.Kind), c.Name, c.Topic, c.Purpose, nullable(c.DMUserID),
		boolInt(c.Archived), boolInt(c.ExtShared), c.Created, rawJSON(c.Raw), t.now.UnixMilli()); err != nil {
		return fmt.Errorf("upsert conversation %s: %w", c.ID, err)
	}
	if isNew {
		if err := coverage.Ensure(t.ctx, t.tx, t.team, c.ID, coverage.Stale, t.now); err != nil {
			return err
		}
		t.MarkCoverage()
	} else if TierOf(oldKind, joined == 1) != TierOf(c.Kind, joined == 1) {
		if err := t.enqueue(t.team, c.ID, "", "", OpTier); err != nil {
			return err
		}
	}
	_, err = t.SetMembership(c.ID, c.Joined)
	return err
}

// SetMembers replaces a conversation's member list.
func (t *TeamTx) SetMembers(conversation string, users []string) error {
	if _, err := t.exec("DELETE FROM conversation_members WHERE team_id = ? AND conversation_id = ?",
		t.team, conversation); err != nil {
		return fmt.Errorf("set members of %s: %w", conversation, err)
	}
	for _, u := range users {
		if _, err := t.exec(`INSERT INTO conversation_members (team_id, conversation_id, user_id) VALUES (?, ?, ?)
			ON CONFLICT DO NOTHING`, t.team, conversation, u); err != nil {
			return fmt.Errorf("set members of %s: %w", conversation, err)
		}
	}
	return nil
}

// Conversation reads one conversation.
func (s *Store) Conversation(ctx context.Context, team, id string) (Conversation, error) {
	return scanConversation(s.reader.QueryRowContext(ctx, conversationQuery, team, id), id)
}

// Conversation reads one conversation inside the transaction.
func (t *TeamTx) Conversation(id string) (Conversation, error) {
	return scanConversation(t.queryRow(conversationQuery, t.team, id), id)
}

const conversationQuery = `SELECT kind, name, topic, purpose, dm_user_id, joined, archived, is_ext_shared, created, raw
	FROM conversations WHERE team_id = ? AND id = ?`

func scanConversation(row *sql.Row, id string) (Conversation, error) {
	c := Conversation{ID: id}
	var dmUser sql.NullString
	var joined, archived, shared int
	var raw string
	err := row.Scan(&c.Kind, &c.Name, &c.Topic, &c.Purpose, &dmUser, &joined, &archived, &shared, &c.Created, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return Conversation{}, fmt.Errorf("conversation %s: %w", id, ErrNotFound)
	}
	if err != nil {
		return Conversation{}, fmt.Errorf("read conversation %s: %w", id, err)
	}
	c.DMUserID, c.Joined, c.Archived, c.ExtShared = dmUser.String, joined == 1, archived == 1, shared == 1
	c.Raw = json.RawMessage(raw)
	return c, nil
}

func rawJSON(b json.RawMessage) string {
	if len(b) == 0 {
		return "{}"
	}
	return string(b)
}
