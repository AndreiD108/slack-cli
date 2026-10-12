package store

import (
	"context"
	"database/sql"
	"fmt"
)

// MessageFilter selects undeleted messages across conversations, including replies.
// Bounds are inclusive. BeforeTS and BeforeConversation form an exclusive key.
// Contains is a literal, case-insensitive text filter.
type MessageFilter struct {
	Users                        []string
	Kinds                        []Kind
	Joined                       *bool
	Since, Until                 string
	Contains                     string
	BeforeTS, BeforeConversation string
	Limit                        int
}

// ListMessages enumerates stored messages by ts DESC, conversation_id DESC.
func (s *Store) ListMessages(ctx context.Context, team string, f MessageFilter) ([]Message, error) {
	q := `SELECT m.conversation_id, m.ts, COALESCE(m.thread_ts, ''), COALESCE(m.user_id, ''),
 COALESCE(m.subtype, ''), m.text, m.bot_name, m.attachments, m.files,
 COALESCE(m.edited_ts, ''), m.reply_count, COALESCE(m.latest_reply, ''), m.bot_post, m.revision
 FROM messages m JOIN conversations c ON c.team_id = m.team_id AND c.id = m.conversation_id
 WHERE m.team_id = ? AND m.deleted = 0`
	args := []any{team}
	q, args = inList(q, args, "m.user_id", f.Users)
	kinds := make([]string, len(f.Kinds))
	for i, k := range f.Kinds {
		kinds[i] = string(k)
	}
	q, args = inList(q, args, "c.kind", kinds)
	if f.Joined != nil {
		q, args = q+" AND c.joined = ?", append(args, boolInt(*f.Joined))
	}
	if f.Since != "" {
		q, args = q+" AND m.ts >= ?", append(args, f.Since)
	}
	if f.Until != "" {
		q, args = q+" AND m.ts <= ?", append(args, f.Until)
	}
	if f.BeforeTS != "" {
		q, args = q+" AND (m.ts, m.conversation_id) < (?, ?)", append(args, f.BeforeTS, f.BeforeConversation)
	}
	q, args = containsClause(q, args, "m.", f.Contains)
	q += " ORDER BY m.ts DESC, m.conversation_id DESC LIMIT ?"
	rows, err := s.reader.QueryContext(ctx, q, append(args, f.Limit)...)
	if err != nil {
		return nil, fmt.Errorf("list messages: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Message
	for rows.Next() {
		var m Message
		var attachments, files sql.NullString
		var botPost int
		if err := rows.Scan(&m.Conversation, &m.TS, &m.ThreadTS, &m.User, &m.Subtype, &m.Text,
			&m.BotName, &attachments, &files, &m.EditedTS, &m.ReplyCount, &m.LatestReply, &botPost, &m.Revision); err != nil {
			return nil, fmt.Errorf("list messages: %w", err)
		}
		m.Attachments, m.Files, m.BotPost = nullableRaw(attachments), nullableRaw(files), botPost == 1
		out = append(out, m)
	}
	return out, rows.Err()
}
