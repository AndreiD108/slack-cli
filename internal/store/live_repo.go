package store

import (
	"errors"
	"fmt"
	"time"
)

// LiveCheckpoint is the checkpoint kind holding the newest message ts
// applied to a conversation from the feed or proven by reconciliation.
const LiveCheckpoint = "live"

// Message reads one message row inside the transaction, tombstones included.
func (t *TeamTx) Message(conversation, ts string) (Message, error) {
	return t.message(conversation, ts)
}

// EditMessage upserts m and replaces its files but keeps its reactions, which
// an edit event may omit. It follows WriteMessage's no-op rules.
func (t *TeamTx) EditMessage(m Message, files []File) (bool, error) {
	changed, superseded, err := t.upsertMessage(m)
	if err != nil || superseded {
		return false, err
	}
	return changed, t.SetFiles(m.Conversation, m.TS, files)
}

// NoteReply records a reply row just stored for the first time on a stored
// parent. latest_reply moves to the newer of the two. When every reply was
// fetched, the count is the stored replies and the thread stays fetched;
// otherwise the count is the larger of the stored count and the stored
// replies, since a message_replied event may already have counted this
// reply; the thread then has replies to fetch, the fetch sets the count, and
// the scheduler re-plans. Reports false when the parent is not stored.
func (t *TeamTx) NoteReply(conversation, parent, reply string) (bool, error) {
	p, complete, ok, err := t.parent(conversation, parent)
	if err != nil || !ok {
		return false, err
	}
	latest := p.LatestReply
	if compareTS(reply, latest) > 0 {
		latest = reply
	}
	count, _, err := t.storedReplies(conversation, parent)
	if err != nil {
		return false, err
	}
	if !complete {
		count = max(count, p.ReplyCount)
	}
	if count == p.ReplyCount && latest == p.LatestReply && p.ThreadTS == parent {
		return false, nil
	}
	if err := t.setThread(conversation, parent, count, latest); err != nil {
		return false, err
	}
	if !complete {
		t.MarkCoverage()
		return true, nil
	}
	return true, t.SetCheckpoint(conversation, RepliesCheckpoint(parent), latest)
}

// DropReply updates a stored parent after one of its replies was deleted.
// When every reply was fetched, the count and latest reply come from the
// stored replies; otherwise the count drops by one and the latest reply
// stays, so the thread stays a target and its next fetch corrects both.
// Reports false when nothing changed or the parent is not stored.
func (t *TeamTx) DropReply(conversation, parent string) (bool, error) {
	p, complete, ok, err := t.parent(conversation, parent)
	if err != nil || !ok {
		return false, err
	}
	count, latest := max(p.ReplyCount-1, 0), p.LatestReply
	if complete {
		if count, latest, err = t.storedReplies(conversation, parent); err != nil {
			return false, err
		}
	}
	if count == p.ReplyCount && latest == p.LatestReply {
		return false, nil
	}
	t.MarkCoverage()
	return true, t.setThread(conversation, parent, count, latest)
}

// SetThreadState applies Slack's reply count and latest reply to a stored
// parent. Thread state only moves forward: a newer latest reply, or the same
// one with a higher count. An older snapshot cannot be told from a deletion,
// so deletions lower the state through DropReply instead. A snapshot whose
// latest reply the replies checkpoint already covers adds nothing: every
// reply up to it is stored, deletions included. Reports false when nothing
// changed or the parent is not stored.
func (t *TeamTx) SetThreadState(conversation, parent string, count int, latest string) (bool, error) {
	p, err := t.message(conversation, parent)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil || p.Deleted {
		return false, err
	}
	fetched, _, err := t.Checkpoint(conversation, RepliesCheckpoint(parent))
	if err != nil || (fetched != "" && compareTS(latest, fetched) <= 0) {
		return false, err
	}
	order := compareTS(latest, p.LatestReply)
	if order < 0 || (order == 0 && count <= p.ReplyCount && p.ThreadTS == parent) {
		return false, nil
	}
	// The thread may now have replies to fetch: the scheduler re-plans.
	t.MarkCoverage()
	return true, t.setThread(conversation, parent, count, latest)
}

// NoteLatestReply records that Slack holds reply under a stored parent
// without the reply itself. A reply not stored makes the thread a fetch
// target: latest_reply moves to it when newer, the count becomes at least
// the stored replies plus this one, and when the reply sits at or below the
// replies fetched (a later reply was fetched live and moved the mark past
// it) the mark is cleared, so the fetch reads the whole thread. Reports
// false when the reply is stored, a pending fetch already covers it, or the
// parent is not stored.
func (t *TeamTx) NoteLatestReply(conversation, parent, reply string) (bool, error) {
	p, _, ok, err := t.parent(conversation, parent)
	if err != nil || !ok {
		return false, err
	}
	if _, err := t.message(conversation, reply); err == nil {
		return false, nil
	} else if !errors.Is(err, ErrNotFound) {
		return false, err
	}
	fetched, _, err := t.Checkpoint(conversation, RepliesCheckpoint(parent))
	if err != nil {
		return false, err
	}
	newer, below := compareTS(reply, p.LatestReply) > 0, fetched != "" && compareTS(reply, fetched) <= 0
	if !newer && !below {
		return false, nil
	}
	count, _, err := t.storedReplies(conversation, parent)
	if err != nil {
		return false, err
	}
	if below {
		if err := t.SetCheckpoint(conversation, RepliesCheckpoint(parent), ""); err != nil {
			return false, err
		}
	}
	t.MarkCoverage()
	return true, t.setThread(conversation, parent, max(count+1, p.ReplyCount), newerTS(reply, p.LatestReply))
}

func newerTS(a, b string) string {
	if compareTS(a, b) > 0 {
		return a
	}
	return b
}

// RepairThreadState applies Slack's reply count and latest reply to a stored
// parent after an outage, when the replies fetched may not be every reply
// Slack holds: a count other than the stored replies or a newer latest reply
// clears the fetched mark and makes the thread a target, so the fetch reads
// and compares the whole thread. Reports false when the stored replies match,
// Slack shows no replies left (nothing to fetch), or the parent is not
// stored.
func (t *TeamTx) RepairThreadState(conversation, parent string, count int, latest string) (bool, error) {
	p, _, ok, err := t.parent(conversation, parent)
	if err != nil || !ok || count == 0 {
		return false, err
	}
	stored, _, err := t.storedReplies(conversation, parent)
	if err != nil {
		return false, err
	}
	if count == stored && compareTS(latest, p.LatestReply) <= 0 {
		return false, nil
	}
	if err := t.SetCheckpoint(conversation, RepliesCheckpoint(parent), ""); err != nil {
		return false, err
	}
	t.MarkCoverage()
	return true, t.setThread(conversation, parent, count, newerTS(latest, p.LatestReply))
}

// parent reads a stored, undeleted thread parent and whether every reply up
// to its latest was fetched; ok is false when there is none.
func (t *TeamTx) parent(conversation, ts string) (p Message, complete, ok bool, err error) {
	p, err = t.message(conversation, ts)
	if errors.Is(err, ErrNotFound) {
		return p, false, false, nil
	}
	if err != nil || p.Deleted {
		return p, false, false, err
	}
	fetched, _, err := t.Checkpoint(conversation, RepliesCheckpoint(ts))
	if err != nil {
		return p, false, false, err
	}
	return p, p.ReplyCount == 0 || compareTS(fetched, p.LatestReply) >= 0, true, nil
}

// storedReplies counts parent's stored, undeleted replies and returns the
// newest; "" when none.
func (t *TeamTx) storedReplies(conversation, parent string) (int, string, error) {
	var count int
	var latest string
	if err := t.queryRow(`SELECT COUNT(*), COALESCE(MAX(ts), '') FROM messages WHERE team_id = ?
		AND conversation_id = ? AND thread_ts = ? AND ts <> thread_ts AND deleted = 0`,
		t.team, conversation, parent).Scan(&count, &latest); err != nil {
		return 0, "", fmt.Errorf("count replies of %s/%s: %w", conversation, parent, err)
	}
	return count, latest, nil
}

func (t *TeamTx) setThread(conversation, parent string, count int, latest string) error {
	if _, err := t.exec(`UPDATE messages SET thread_ts = ts, reply_count = ?, latest_reply = ?,
			revision = revision + 1, updated_at = ?
		WHERE team_id = ? AND conversation_id = ? AND ts = ?`,
		count, nullable(latest), t.now.UnixMilli(), t.team, conversation, parent); err != nil {
		return fmt.Errorf("update thread %s/%s: %w", conversation, parent, err)
	}
	return t.enqueue(t.team, conversation, parent, parent, OpEdit)
}

// AddReaction records user's reaction on a stored message and reports
// whether it was new. ErrNotFound when the message is not stored; a
// tombstone keeps no reactions.
func (t *TeamTx) AddReaction(conversation, ts, name, user string) (bool, error) {
	return t.reaction(conversation, ts, ReactionAdded, `INSERT INTO reactions (team_id, conversation_id, ts, name, user_id)
		VALUES (?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`, name, user)
}

// RemoveReaction deletes user's reaction and reports whether it was stored.
// ErrNotFound when the message is not stored.
func (t *TeamTx) RemoveReaction(conversation, ts, name, user string) (bool, error) {
	return t.reaction(conversation, ts, ReactionRemoved, `DELETE FROM reactions
		WHERE team_id = ? AND conversation_id = ? AND ts = ? AND name = ? AND user_id = ?`, name, user)
}

func (t *TeamTx) reaction(conversation, ts string, kind JournalKind, query, name, user string) (bool, error) {
	m, err := t.message(conversation, ts)
	if err != nil || m.Deleted {
		return false, err
	}
	res, err := t.exec(query, t.team, conversation, ts, name, user)
	if err != nil {
		return false, fmt.Errorf("reaction on %s/%s: %w", conversation, ts, err)
	}
	n, err := res.RowsAffected()
	if err != nil || n == 0 {
		return false, err
	}
	return true, t.recordJournal(kind, m, name, user)
}

// TimelineTS lists the stored, undeleted top-level messages and thread
// parents of conversation with from <= ts <= to that were last written
// before before.
func (t *TeamTx) TimelineTS(conversation, from, to string, before time.Time) ([]string, error) {
	return t.tsList(`SELECT ts FROM messages WHERE team_id = ? AND conversation_id = ? AND deleted = 0
		AND (thread_ts IS NULL OR thread_ts = ts) AND ts >= ? AND ts <= ? AND updated_at < ?`,
		t.team, conversation, from, to, before.UnixMilli())
}

// ReplyTS lists the stored, undeleted replies of parent with ts >= from
// that were last written before before.
func (t *TeamTx) ReplyTS(conversation, parent, from string, before time.Time) ([]string, error) {
	return t.tsList(`SELECT ts FROM messages WHERE team_id = ? AND conversation_id = ? AND deleted = 0
		AND thread_ts = ? AND ts <> thread_ts AND ts >= ? AND updated_at < ?`,
		t.team, conversation, parent, from, before.UnixMilli())
}

func (t *TeamTx) tsList(query string, args ...any) ([]string, error) {
	rows, err := t.tx.QueryContext(t.ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list messages: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var ts string
		if err := rows.Scan(&ts); err != nil {
			return nil, fmt.Errorf("list messages: %w", err)
		}
		out = append(out, ts)
	}
	return out, rows.Err()
}
