package index

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/AndreiD108/slack-cli/internal/foreground"
	"github.com/AndreiD108/slack-cli/internal/normalize"
	"github.com/AndreiD108/slack-cli/internal/search/chunker"
)

// message is a stored message rendered for chunking.
type message struct {
	chunker.Message
	revision int64
	users    []string // author and mentioned users, as rendered
}

// page is one query's result: the rendered messages, and the row count and
// last ts of the rows the query returned, which paging relies on because a
// row that renders to nothing is still a row.
type page struct {
	msgs []message
	rows int
	last string // ts of the last row in query order; "" for no rows
}

// loader reads one conversation's messages and renders them.
type loader struct {
	db         *sql.DB
	team, conv string
	names      names
}

// names caches display names per team for one drain.
type names map[string]map[string]string

const messageColumns = `ts, COALESCE(user_id, ''), text, revision, bot_name, COALESCE(attachments, '')`

func (l *loader) query(ctx context.Context, where string, args ...any) (page, error) {
	if err := foreground.Wait(ctx); err != nil {
		return page{}, err
	}
	rows, err := l.db.QueryContext(ctx, "SELECT "+messageColumns+` FROM messages
		WHERE team_id = ? AND conversation_id = ? AND deleted = 0 AND `+where,
		append([]any{l.team, l.conv}, args...)...)
	if err != nil {
		return page{}, fmt.Errorf("read messages of %s: %w", l.conv, err)
	}
	defer func() { _ = rows.Close() }()
	type row struct {
		ts, user, text, botName, attachments string
		revision                             int64
	}
	var got []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.ts, &r.user, &r.text, &r.revision, &r.botName, &r.attachments); err != nil {
			return page{}, fmt.Errorf("read messages of %s: %w", l.conv, err)
		}
		got = append(got, r)
	}
	if err := rows.Err(); err != nil {
		return page{}, fmt.Errorf("read messages of %s: %w", l.conv, err)
	}
	if len(got) == 0 {
		return page{}, nil
	}
	pg := page{rows: len(got), last: got[len(got)-1].ts}
	if err := l.loadNames(ctx); err != nil {
		return page{}, err
	}
	lo, hi := got[0].ts, got[0].ts
	for _, r := range got {
		lo, hi = min(lo, r.ts), max(hi, r.ts)
	}
	files, err := l.files(ctx, lo, hi)
	if err != nil {
		return page{}, err
	}
	// A message that renders to nothing is not content: it is left out, as
	// a deleted one would be.
	var msgs []chunker.Message
	var out []message
	for _, r := range got {
		text, users := render(l.names[l.team], r.user, r.text, r.botName, r.attachments, files[r.ts])
		if text == "" {
			continue
		}
		msgs = append(msgs, chunker.Message{TS: r.ts, Author: r.user, Text: text})
		out = append(out, message{revision: r.revision, users: users})
	}
	chunker.Measure(msgs)
	for i := range out {
		out[i].Message = msgs[i]
	}
	pg.msgs = out
	return pg, nil
}

// messagesOf returns the chunker view; it aliases out's elements.
func messagesOf(out []message) []chunker.Message {
	msgs := make([]chunker.Message, len(out))
	for i := range out {
		msgs[i] = out[i].Message
	}
	return msgs
}

func (l *loader) files(ctx context.Context, lo, hi string) (map[string][]string, error) {
	rows, err := l.db.QueryContext(ctx, `SELECT ts, CASE WHEN name <> '' THEN name ELSE title END FROM files
		WHERE team_id = ? AND conversation_id = ? AND ts BETWEEN ? AND ? ORDER BY ts, rowid`, l.team, l.conv, lo, hi)
	if err != nil {
		return nil, fmt.Errorf("read files of %s: %w", l.conv, err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string][]string{}
	for rows.Next() {
		var ts, name string
		if err := rows.Scan(&ts, &name); err != nil {
			return nil, fmt.Errorf("read files of %s: %w", l.conv, err)
		}
		if name != "" {
			out[ts] = append(out[ts], name)
		}
	}
	return out, rows.Err()
}

// render is a stored message as chunks hold it, and the users it names
// (author first, then mentions); "" when it renders to nothing.
func render(names map[string]string, user, text, botName, attachments string, files []string) (string, []string) {
	var users []string
	if user != "" {
		users = append(users, user)
	}
	mention := func(id string) string {
		users = append(users, id)
		return names[id]
	}
	author := names[user]
	if author == "" {
		author = firstNonEmpty(botName, user, "unknown")
	}
	return chunker.Render(author, text, normalize.DecodeAttachments([]byte(attachments)), files, mention), users
}

func (l *loader) loadNames(ctx context.Context) error {
	if _, ok := l.names[l.team]; ok {
		return nil
	}
	team, err := teamNames(ctx, l.db, l.team)
	if err != nil {
		return err
	}
	l.names[l.team] = team
	return nil
}

// teamNames maps the team's user ids to the names chunks show.
func teamNames(ctx context.Context, db Querier, team string) (map[string]string, error) {
	rows, err := db.QueryContext(ctx, `SELECT id, CASE WHEN display_name <> '' THEN display_name
		WHEN real_name <> '' THEN real_name ELSE name END FROM users WHERE team_id = ?`, team)
	if err != nil {
		return nil, fmt.Errorf("read user names: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]string{}
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, fmt.Errorf("read user names: %w", err)
		}
		out[id] = name
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read user names: %w", err)
	}
	return out, nil
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// thread is every undeleted message of the thread, parent first.
func (l *loader) thread(ctx context.Context, threadTS string) ([]message, error) {
	pg, err := l.query(ctx, "thread_ts = ? ORDER BY ts", threadTS)
	return pg.msgs, err
}

// timeline reads top-level messages outside threads, limit rows a page.
func (l *loader) timelineBefore(ctx context.Context, ts string, limit int) (page, error) {
	return l.query(ctx, "thread_ts IS NULL AND ts < ? ORDER BY ts DESC LIMIT ?", ts, limit)
}

func (l *loader) timelineAfter(ctx context.Context, ts string, inclusive bool, limit int) (page, error) {
	op := ">"
	if inclusive {
		op = ">="
	}
	return l.query(ctx, "thread_ts IS NULL AND ts "+op+" ? ORDER BY ts LIMIT ?", ts, limit)
}

func (l *loader) timelineAll(ctx context.Context) ([]message, error) {
	const batch = 1000
	var msgs []message
	for after := ""; ; {
		pg, err := l.timelineAfter(ctx, after, false, batch)
		if err != nil {
			return nil, err
		}
		msgs = append(msgs, pg.msgs...)
		if pg.rows < batch {
			return msgs, nil
		}
		after = pg.last
	}
}

// threadKeys lists the conversation's threads that have undeleted messages.
func (l *loader) threadKeys(ctx context.Context) ([]string, error) {
	return strings1(ctx, l.db, `SELECT DISTINCT thread_ts FROM messages WHERE team_id = ? AND conversation_id = ?
		AND thread_ts IS NOT NULL AND deleted = 0 ORDER BY thread_ts`, l.team, l.conv)
}

func strings1(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, query string, args ...any,
) ([]string, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}
