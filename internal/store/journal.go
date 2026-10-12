package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// JournalKind identifies a locally observed transition, not its Slack creation time.
type JournalKind string

// Journal event types.
const (
	MessageCreated  JournalKind = "message_created"
	MessageEdited   JournalKind = "message_edited"
	MessageDeleted  JournalKind = "message_deleted"
	ReactionAdded   JournalKind = "reaction_added"
	ReactionRemoved JournalKind = "reaction_removed"
)

// JournalIdentity fences positions across archives, users, and team purges.
// Credential renewal for the same user does not change the identity.
type JournalIdentity struct {
	ArchiveID string
	TeamID    string
	UserID    string
	Epoch     string
}

// JournalPosition names the last consumed sequence within one identity.
// Sequence zero is the beginning of that identity's recording.
type JournalPosition struct {
	JournalIdentity
	Sequence int64
}

// JournalBounds includes an empty journal's durable recording boundary.
type JournalBounds struct {
	Head      JournalPosition
	StartedAt time.Time
}

// JournalEntry holds references and change metadata, never historical content.
// RecordedAt is local observation time, clamped against clock regression.
type JournalEntry struct {
	Sequence     int64
	TeamID       string
	UserID       string
	RecordedAt   time.Time
	Kind         JournalKind
	Conversation string
	TS           string
	ThreadTS     string
	AuthorID     string
	Reaction     string
	ActorID      string
}

// ErrJournalIdentity means a position belongs to a different or purged archive scope.
var ErrJournalIdentity = errors.New("journal identity does not match the archive scope")

// ErrJournalPosition means a position is outside the recorded sequence.
var ErrJournalPosition = errors.New("journal position is outside the recorded sequence")

// ErrJournalBeforeStart means the requested history predates local recording.
var ErrJournalBeforeStart = errors.New("requested time precedes journal recording")

// Journal returns the recording boundary and latest sequence for the bound user.
func (s *Store) Journal(ctx context.Context, team, user string) (JournalBounds, error) {
	return journalBounds(ctx, s.reader, team, user)
}

// Journal reads a boundary in the transaction that will store a consumer start.
func (t *TeamTx) Journal(user string) (JournalBounds, error) {
	return journalBounds(t.ctx, t.tx, t.team, user)
}

type journalReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func journalBounds(ctx context.Context, reader journalReader, team, user string) (JournalBounds, error) {
	var b JournalBounds
	var at int64
	err := reader.QueryRowContext(ctx, `SELECT a.id, j.team_id, j.user_id, j.epoch, j.started_at,
		MAX(j.purged_through, COALESCE((SELECT MAX(sequence) FROM change_journal WHERE team_id = j.team_id AND user_id = j.user_id), 0))
		FROM journal_scopes j CROSS JOIN archive a WHERE j.team_id = ? AND j.user_id = ?`, team, user).
		Scan(&b.Head.ArchiveID, &b.Head.TeamID, &b.Head.UserID, &b.Head.Epoch, &at, &b.Head.Sequence)
	if errors.Is(err, sql.ErrNoRows) {
		return b, ErrJournalIdentity
	}
	if err != nil {
		return b, fmt.Errorf("read journal boundary: %w", err)
	}
	b.StartedAt = time.UnixMilli(at)
	return b, nil
}

// JournalAt returns the position just before at: reading after it includes all
// entries recorded at that time, ordered by sequence even when times tie.
func (s *Store) JournalAt(ctx context.Context, identity JournalIdentity, at time.Time) (JournalPosition, error) {
	return journalAt(ctx, s.reader, identity, at)
}

// JournalAt resolves a historical start inside a consumer registration transaction.
func (t *TeamTx) JournalAt(identity JournalIdentity, at time.Time) (JournalPosition, error) {
	if identity.TeamID != t.team {
		return JournalPosition{}, ErrJournalIdentity
	}
	return journalAt(t.ctx, t.tx, identity, at)
}

func journalAt(ctx context.Context, reader journalReader, identity JournalIdentity, at time.Time) (JournalPosition, error) {
	p := JournalPosition{JournalIdentity: identity}
	boundary := at.UnixMilli()
	if at.After(time.UnixMilli(boundary)) {
		boundary++
	}
	var start int64
	err := reader.QueryRowContext(ctx, `SELECT j.started_at,
		COALESCE((SELECT sequence FROM change_journal WHERE team_id = j.team_id AND user_id = j.user_id
		AND recorded_at < ? ORDER BY recorded_at DESC, sequence DESC LIMIT 1), 0) FROM journal_scopes j CROSS JOIN archive a
		WHERE a.id = ? AND j.team_id = ? AND j.user_id = ? AND j.epoch = ?`,
		boundary, identity.ArchiveID, identity.TeamID, identity.UserID, identity.Epoch).Scan(&start, &p.Sequence)
	if errors.Is(err, sql.ErrNoRows) {
		return p, ErrJournalIdentity
	}
	if err != nil {
		return p, fmt.Errorf("resolve journal time: %w", err)
	}
	if at.UnixMilli() < start {
		return p, ErrJournalBeforeStart
	}
	return p, nil
}

// ValidateJournalPosition rejects positions from another identity or sequences
// never recorded; one an age purge deleted stays valid.
func (t *TeamTx) ValidateJournalPosition(p JournalPosition) error {
	if p.TeamID != t.team {
		return ErrJournalIdentity
	}
	b, err := t.Journal(p.UserID)
	if err != nil {
		return err
	}
	if b.Head.JournalIdentity != p.JournalIdentity {
		return ErrJournalIdentity
	}
	if p.Sequence == 0 {
		return nil
	}
	var found bool
	err = t.queryRow(`SELECT EXISTS (SELECT 1 FROM change_journal WHERE team_id = ? AND user_id = ? AND sequence = ?)
		OR (? > 0 AND EXISTS (SELECT 1 FROM journal_scopes WHERE team_id = ? AND user_id = ? AND purged_through >= ?))`,
		t.team, p.UserID, p.Sequence, p.Sequence, t.team, p.UserID, p.Sequence).Scan(&found)
	if err != nil {
		return err
	}
	if !found {
		return ErrJournalPosition
	}
	return nil
}

// JournalMissing reports whether any of the user's sequences has no journal row.
func (t *TeamTx) JournalMissing(user string, sequences []int64) (bool, error) {
	members, err := json.Marshal(sequences)
	if err != nil {
		return false, err
	}
	var present int
	err = t.queryRow(`SELECT COUNT(*) FROM change_journal WHERE team_id = ? AND user_id = ?
		AND sequence IN (SELECT value FROM json_each(?))`, t.team, user, string(members)).Scan(&present)
	return present < len(sequences), err
}

// CountJournal counts selected entries after a scoped position in the caller's transaction.
func (t *TeamTx) CountJournal(after JournalPosition, kinds []JournalKind) (int64, error) {
	if err := t.ValidateJournalPosition(after); err != nil {
		return 0, err
	}
	selected, err := json.Marshal(kinds)
	if err != nil {
		return 0, err
	}
	var count int64
	err = t.queryRow(`SELECT COUNT(*) FROM change_journal WHERE team_id = ? AND user_id = ?
		AND sequence > ? AND event_type IN (SELECT value FROM json_each(?))`,
		t.team, after.UserID, after.Sequence, string(selected)).Scan(&count)
	return count, err
}

// JournalEntries reads retained entries after a scoped position. An identity
// check and the page share one SQL snapshot, including when the page is empty.
func (s *Store) JournalEntries(ctx context.Context, after JournalPosition, limit int) ([]JournalEntry, error) {
	if after.Sequence < 0 || limit < 1 {
		return nil, ErrJournalPosition
	}
	rows, err := s.reader.QueryContext(ctx, `SELECT e.sequence, e.recorded_at, e.event_type,
		e.conversation_id, e.ts, e.thread_ts, e.author_id, e.reaction, e.actor_id,
		MAX(j.purged_through, COALESCE((SELECT MAX(sequence) FROM change_journal WHERE team_id = j.team_id AND user_id = j.user_id), 0))
		FROM journal_scopes j CROSS JOIN archive a LEFT JOIN change_journal e
		ON e.team_id = j.team_id AND e.user_id = j.user_id AND e.sequence > ?
		WHERE a.id = ? AND j.team_id = ? AND j.user_id = ? AND j.epoch = ?
		ORDER BY e.sequence LIMIT ?`, after.Sequence, after.ArchiveID, after.TeamID, after.UserID, after.Epoch, limit)
	if err != nil {
		return nil, fmt.Errorf("read journal: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := []JournalEntry{}
	found := false
	for rows.Next() {
		found = true
		var seq, at sql.NullInt64
		var kind, conv, ts, thread, author, reaction, actor sql.NullString
		var head int64
		if err := rows.Scan(&seq, &at, &kind, &conv, &ts, &thread, &author, &reaction, &actor, &head); err != nil {
			return nil, fmt.Errorf("read journal entry: %w", err)
		}
		if after.Sequence > head {
			return nil, ErrJournalPosition
		}
		if !seq.Valid {
			continue
		}
		out = append(out, JournalEntry{
			Sequence: seq.Int64, TeamID: after.TeamID, UserID: after.UserID,
			RecordedAt: time.UnixMilli(at.Int64), Kind: JournalKind(kind.String), Conversation: conv.String,
			TS: ts.String, ThreadTS: thread.String, AuthorID: author.String, Reaction: reaction.String, ActorID: actor.String,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if !found {
		return nil, ErrJournalIdentity
	}
	return out, nil
}

// CollectJournal selects at most limit matches and a safe examined boundary.
// Excluded events through the returned boundary can be acknowledged with the matches.
func (t *TeamTx) CollectJournal(after JournalPosition, kinds []JournalKind, limit int) ([]JournalEntry, JournalPosition, error) {
	if limit < 1 {
		return nil, after, ErrJournalPosition
	}
	if err := t.ValidateJournalPosition(after); err != nil {
		return nil, after, err
	}
	bounds, err := t.Journal(after.UserID)
	if err != nil {
		return nil, after, err
	}
	selected, err := json.Marshal(kinds)
	if err != nil {
		return nil, after, err
	}
	rows, err := t.tx.QueryContext(t.ctx, `SELECT sequence, recorded_at, event_type,
		conversation_id, ts, thread_ts, author_id, reaction, actor_id FROM change_journal
		WHERE team_id = ? AND user_id = ? AND sequence > ?
		AND event_type IN (SELECT value FROM json_each(?)) ORDER BY sequence LIMIT ?`,
		t.team, after.UserID, after.Sequence, string(selected), limit+1)
	if err != nil {
		return nil, after, err
	}
	defer func() { _ = rows.Close() }()
	out := []JournalEntry{}
	for rows.Next() {
		v := JournalEntry{TeamID: t.team, UserID: after.UserID}
		var at int64
		if err := rows.Scan(&v.Sequence, &at, &v.Kind, &v.Conversation, &v.TS, &v.ThreadTS, &v.AuthorID, &v.Reaction, &v.ActorID); err != nil {
			return nil, after, err
		}
		v.RecordedAt = time.UnixMilli(at).UTC()
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		return nil, after, err
	}
	end := bounds.Head
	if len(out) > limit {
		out = out[:limit]
		end.Sequence = out[len(out)-1].Sequence
	}
	return out, end, nil
}

// JournalChanged wakes waiters after a journal commit or purge. Take the channel
// before querying; missed notifications never remove durable entries.
func (s *Store) JournalChanged() <-chan struct{} { return s.journal.wait() }

func (t *TeamTx) recordJournal(kind JournalKind, m Message, reaction, actor string) error {
	_, err := t.exec(`INSERT INTO change_journal
		(team_id, user_id, recorded_at, event_type, conversation_id, ts, thread_ts, author_id, reaction, actor_id)
		SELECT team_id, user_id, MAX(?, started_at,
		COALESCE((SELECT recorded_at FROM change_journal ORDER BY sequence DESC LIMIT 1), started_at),
		(SELECT MAX(purged_recorded_at) FROM journal_scopes)),
		?, ?, ?, ?, ?, ?, ? FROM journal_scopes WHERE team_id = ?`,
		t.now.UnixMilli(), kind, m.Conversation, m.TS, m.ThreadTS, m.User, reaction, actor, t.team)
	if err != nil {
		return fmt.Errorf("record journal change: %w", err)
	}
	t.journalChanged = true
	return nil
}
