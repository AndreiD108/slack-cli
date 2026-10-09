package index

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/AndreiD108/slack-cli/internal/reads"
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

const messageColumns = `ts, COALESCE(user_id, ''), text, revision, raw`

func (l *loader) query(ctx context.Context, where string, args ...any) (page, error) {
	rows, err := l.db.QueryContext(ctx, "SELECT "+messageColumns+` FROM messages
		WHERE team_id = ? AND conversation_id = ? AND deleted = 0 AND `+where,
		append([]any{l.team, l.conv}, args...)...)
	if err != nil {
		return page{}, fmt.Errorf("read messages of %s: %w", l.conv, err)
	}
	defer func() { _ = rows.Close() }()
	type raw struct {
		ts, user, text, raw string
		revision            int64
	}
	var got []raw
	for rows.Next() {
		var r raw
		if err := rows.Scan(&r.ts, &r.user, &r.text, &r.revision, &r.raw); err != nil {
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
		var users []string
		if r.user != "" {
			users = append(users, r.user)
		}
		mention := func(id string) string {
			users = append(users, id)
			return l.mention(id)
		}
		m := parseRaw(r.raw)
		author := l.mention(r.user)
		if author == "" {
			author = firstNonEmpty(m.botName(), r.user, "unknown")
		}
		text := chunker.Render(author, r.text, reads.Attachments(m.Attachments), files[r.ts], mention)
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

func (l *loader) loadNames(ctx context.Context) error {
	if _, ok := l.names[l.team]; ok {
		return nil
	}
	rows, err := l.db.QueryContext(ctx, `SELECT id, CASE WHEN display_name <> '' THEN display_name
		WHEN real_name <> '' THEN real_name ELSE name END FROM users WHERE team_id = ?`, l.team)
	if err != nil {
		return fmt.Errorf("read user names: %w", err)
	}
	defer func() { _ = rows.Close() }()
	team := map[string]string{}
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return fmt.Errorf("read user names: %w", err)
		}
		team[id] = name
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read user names: %w", err)
	}
	l.names[l.team] = team
	return nil
}

func (l *loader) mention(id string) string { return l.names[l.team][id] }

// rawMessage is the part of a message's raw JSON the index renders.
type rawMessage struct {
	Username   string `json:"username"`
	BotProfile struct {
		Name string `json:"name"`
	} `json:"bot_profile"`
	BotID       string          `json:"bot_id"`
	Attachments json.RawMessage `json:"attachments"`
}

func parseRaw(raw string) rawMessage {
	var m rawMessage
	_ = json.Unmarshal([]byte(raw), &m)
	return m
}

// botName is a bot message's author label: username, bot profile name, or
// bot id; "" for a member's message.
func (m rawMessage) botName() string {
	return firstNonEmpty(strings.TrimSpace(m.Username), strings.TrimSpace(m.BotProfile.Name), m.BotID)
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
	pg, err := l.query(ctx, "thread_ts IS NULL ORDER BY ts")
	return pg.msgs, err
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
