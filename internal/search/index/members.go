package index

import (
	"context"
	"fmt"
	"slices"
	"strings"
)

// Member is a chunk's member message as the index renders it for chunking.
type Member struct {
	TS, Author, Text string
}

type memberKey struct{ conv, ts string }

// MemberReader shares names and rendered messages within one team's search snapshot.
type MemberReader struct {
	names map[string]string
	text  map[memberKey]string
}

// Members reads eligible members as the index renders them, oldest first per
// chunk. Deleted messages and messages that render to nothing are left out.
func (r *MemberReader) Members(ctx context.Context, db Querier, team string, ids []int64, eligible func(Member) bool) (map[int64][]Member, error) {
	out := map[int64][]Member{}
	if len(ids) == 0 {
		return out, nil
	}
	if r.names == nil {
		var err error
		r.names, err = teamNames(ctx, db, team)
		if err != nil {
			return nil, err
		}
		r.text = map[memberKey]string{}
	}
	for batch := range slices.Chunk(ids, 500) {
		args := make([]any, len(batch))
		for i, id := range batch {
			args[i] = id
		}
		in := "(?" + strings.Repeat(", ?", len(batch)-1) + ")"
		files, err := memberFiles(ctx, db, in, args)
		if err != nil {
			return nil, err
		}
		rows, err := db.QueryContext(ctx, `SELECT cm.chunk_id, m.conversation_id, m.ts, COALESCE(m.user_id, ''), m.text,
				m.bot_name, COALESCE(m.attachments, '')
			FROM chunk_messages cm JOIN messages m
				ON m.team_id = cm.team_id AND m.conversation_id = cm.conversation_id AND m.ts = cm.ts
			WHERE cm.chunk_id IN `+in+` AND m.deleted = 0 ORDER BY cm.chunk_id, m.ts`, args...)
		if err != nil {
			return nil, fmt.Errorf("read chunk members: %w", err)
		}
		for rows.Next() {
			var id int64
			var conv, ts, user, text, botName, attachments string
			if err := rows.Scan(&id, &conv, &ts, &user, &text, &botName, &attachments); err != nil {
				_ = rows.Close()
				return nil, fmt.Errorf("read chunk members: %w", err)
			}
			m := Member{TS: ts, Author: user}
			if !eligible(m) {
				continue
			}
			k := memberKey{conv, ts}
			rendered, ok := r.text[k]
			if !ok {
				rendered, _ = render(r.names, user, text, botName, attachments, files[k])
				r.text[k] = rendered
			}
			if rendered != "" {
				m.Text = rendered
				out[id] = append(out[id], m)
			}
		}
		_ = rows.Close()
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("read chunk members: %w", err)
		}
	}
	return out, nil
}

// memberFiles lists the file names of the messages in the chunks bound by
// in, as the loader names them.
func memberFiles(ctx context.Context, db Querier, in string, args []any) (map[memberKey][]string, error) {
	rows, err := db.QueryContext(ctx, `SELECT f.conversation_id, f.ts, CASE WHEN f.name <> '' THEN f.name ELSE f.title END
		FROM files f WHERE f.rowid IN (SELECT f2.rowid FROM chunk_messages cm JOIN files f2
			ON f2.team_id = cm.team_id AND f2.conversation_id = cm.conversation_id AND f2.ts = cm.ts
			WHERE cm.chunk_id IN `+in+`) ORDER BY f.ts, f.rowid`, args...)
	if err != nil {
		return nil, fmt.Errorf("read chunk member files: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[memberKey][]string{}
	for rows.Next() {
		var k memberKey
		var name string
		if err := rows.Scan(&k.conv, &k.ts, &name); err != nil {
			return nil, fmt.Errorf("read chunk member files: %w", err)
		}
		if name != "" {
			out[k] = append(out[k], name)
		}
	}
	return out, rows.Err()
}
