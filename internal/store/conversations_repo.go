package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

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

// ConversationFilter selects conversations; zero fields do not filter. Rows
// come sorted by name, then id, starting after (AfterName, AfterID).
type ConversationFilter struct {
	IDs          []string
	Kinds        []Kind
	Joined       *bool
	Archived     *bool
	NameContains string // case-insensitive for ASCII
	Name         string // exact, case-insensitive for ASCII
	DMUsers      []string
	AfterName    string
	AfterID      string
	Limit        int // 0: no limit
}

// Conversations lists the team's conversations that match f.
func (s *Store) Conversations(ctx context.Context, team string, f ConversationFilter) ([]Conversation, error) {
	q := `SELECT id, kind, name, topic, purpose, dm_user_id, joined, archived, is_ext_shared, created, raw
		FROM conversations WHERE team_id = ?`
	args := []any{team}
	q, args = inList(q, args, "id", f.IDs)
	kinds := make([]string, len(f.Kinds))
	for i, k := range f.Kinds {
		kinds[i] = string(k)
	}
	q, args = inList(q, args, "kind", kinds)
	q, args = inList(q, args, "dm_user_id", f.DMUsers)
	if f.Joined != nil {
		q, args = q+" AND joined = ?", append(args, boolInt(*f.Joined))
	}
	if f.Archived != nil {
		q, args = q+" AND archived = ?", append(args, boolInt(*f.Archived))
	}
	if f.NameContains != "" {
		q, args = q+" AND instr(lower(name), lower(?)) > 0", append(args, f.NameContains)
	}
	if f.Name != "" {
		q, args = q+" AND lower(name) = lower(?)", append(args, f.Name)
	}
	if f.AfterName != "" || f.AfterID != "" {
		q, args = q+" AND (name > ? OR (name = ? AND id > ?))", append(args, f.AfterName, f.AfterName, f.AfterID)
	}
	q += " ORDER BY name, id"
	if f.Limit > 0 {
		q, args = q+" LIMIT ?", append(args, f.Limit)
	}
	rows, err := s.reader.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("list conversations: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Conversation
	for rows.Next() {
		var c Conversation
		var dmUser sql.NullString
		var joined, archived, shared int
		var raw string
		if err := rows.Scan(&c.ID, &c.Kind, &c.Name, &c.Topic, &c.Purpose, &dmUser, &joined, &archived, &shared,
			&c.Created, &raw); err != nil {
			return nil, fmt.Errorf("list conversations: %w", err)
		}
		c.DMUserID, c.Joined, c.Archived, c.ExtShared = dmUser.String, joined == 1, archived == 1, shared == 1
		c.Raw = json.RawMessage(raw)
		out = append(out, c)
	}
	return out, rows.Err()
}

// ConversationMembers returns the stored member ids of each conversation;
// only DMs have stored members today.
func (s *Store) ConversationMembers(ctx context.Context, team string, conversations []string) (map[string][]string, error) {
	out := map[string][]string{}
	if len(conversations) == 0 {
		return out, nil
	}
	q, args := inList(`SELECT conversation_id, user_id FROM conversation_members WHERE team_id = ?`,
		[]any{team}, "conversation_id", conversations)
	rows, err := s.reader.QueryContext(ctx, q+" ORDER BY conversation_id, user_id", args...)
	if err != nil {
		return nil, fmt.Errorf("read conversation members: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var c, u string
		if err := rows.Scan(&c, &u); err != nil {
			return nil, fmt.Errorf("read conversation members: %w", err)
		}
		out[c] = append(out[c], u)
	}
	return out, rows.Err()
}

// inList appends "AND column IN (...)" for a non-empty values.
func inList(q string, args []any, column string, values []string) (string, []any) {
	if len(values) == 0 {
		return q, args
	}
	q += " AND " + column + " IN (?" + strings.Repeat(", ?", len(values)-1) + ")"
	for _, v := range values {
		args = append(args, v)
	}
	return q, args
}

// GroupDMsWithoutMembers returns the group DMs with no stored members.
func (s *Store) GroupDMsWithoutMembers(ctx context.Context, team string) ([]string, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT id FROM conversations c WHERE team_id = ? AND kind = ?
		AND NOT EXISTS (SELECT 1 FROM conversation_members m WHERE m.team_id = c.team_id AND m.conversation_id = c.id)
		ORDER BY id`, team, KindGroupDM)
	if err != nil {
		return nil, fmt.Errorf("read group DMs without members: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("read group DMs without members: %w", err)
		}
		out = append(out, id)
	}
	return out, rows.Err()
}
