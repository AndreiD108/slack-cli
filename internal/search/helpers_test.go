package search

import (
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/reads"
	"github.com/AndreiD108/slack-cli/internal/search/index"
	"github.com/AndreiD108/slack-cli/internal/store"
)

const team = "T1"

// monday is 2026-10-05 00:00 UTC, the start of ISO week 2026-W41.
var monday = time.Date(2026, 10, 5, 0, 0, 0, 0, time.UTC)

type fixture struct {
	t  *testing.T
	st *store.Store
	s  *Searcher
	sc reads.Scope
}

// newFixture binds a store with members ana (the login), bob, and cy; the
// joined channel C1 general, unjoined C2 random, private P1 secret, the DM
// D1 with bob, and the group DM G1 with bob and cy. Every coverage row is
// current and the feed is live.
func newFixture(t *testing.T) *fixture {
	t.Helper()
	st, err := store.Open(t.Context(), store.Options{Dir: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	require.NoError(t, st.Bind(t.Context(), store.Binding{TeamID: team, Host: "acme.slack.com", Login: "a", UserID: "U1", Generation: 1}))
	f := &fixture{
		t: t, st: st, s: &Searcher{Reads: &reads.Reader{Store: st}},
		sc: reads.Scope{TeamID: team, Workspace: "acme.slack.com", FeedLive: true},
	}
	f.write(func(tx *store.TeamTx) error {
		for _, u := range []store.User{
			{ID: "U1", Name: "ana", DisplayName: "Ana"}, {ID: "U2", Name: "bob"}, {ID: "U3", Name: "cy", RealName: "Cy"},
		} {
			if err := tx.UpsertUser(u); err != nil {
				return err
			}
		}
		for _, c := range []store.Conversation{
			{ID: "C1", Kind: store.KindChannel, Name: "general", Joined: true},
			{ID: "C2", Kind: store.KindChannel, Name: "random"},
			{ID: "P1", Kind: store.KindPrivate, Name: "secret", Joined: true},
			{ID: "D1", Kind: store.KindDM, DMUserID: "U2", Joined: true},
			{ID: "G1", Kind: store.KindGroupDM, Name: "mpdm-ana--bob--cy-1", Joined: true},
		} {
			if err := tx.UpsertConversation(c); err != nil {
				return err
			}
		}
		if err := tx.SetMembers("G1", []string{"U1", "U2", "U3"}); err != nil {
			return err
		}
		_, err := tx.SQL().ExecContext(tx.Context(), "UPDATE coverage SET state = 'current', history_exhausted = 1, newest_ts = '1700000000.000000' WHERE team_id = ?", team)
		return err
	})
	return f
}

func (f *fixture) write(fn func(*store.TeamTx) error) {
	f.t.Helper()
	require.NoError(f.t, f.st.WriteTeam(f.t.Context(), store.Scope{TeamID: team, Generation: 1}, fn))
}

func (f *fixture) exec(q string, args ...any) {
	f.t.Helper()
	f.write(func(tx *store.TeamTx) error {
		_, err := tx.SQL().ExecContext(tx.Context(), q, args...)
		return err
	})
}

// add writes messages; a reply also marks its parent as a thread.
func (f *fixture) add(msgs ...store.Message) {
	f.t.Helper()
	f.write(func(tx *store.TeamTx) error {
		for _, m := range msgs {
			if _, err := tx.WriteMessage(m, nil, nil); err != nil {
				return err
			}
			if m.ThreadTS != "" && m.ThreadTS != m.TS {
				if _, err := tx.NoteReply(m.Conversation, m.ThreadTS, m.TS); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func (f *fixture) drain() {
	f.t.Helper()
	require.NoError(f.t, index.New(f.st, slog.New(slog.NewTextHandler(io.Discard, nil))).Drain(f.t.Context()))
}

func (f *fixture) search(q wire.SearchQuery) wire.SearchResult {
	f.t.Helper()
	out, err := f.s.Search(f.t.Context(), f.sc, q)
	require.NoError(f.t, err)
	return out
}

// at is a ts on day d (0 = monday) at minute m; n orders same-minute ts.
func at(d, m int) string {
	return fmt.Sprintf("%d.%06d", monday.AddDate(0, 0, d).Add(time.Duration(m)*time.Minute).Unix(), 100)
}

// long is text past the timeline growth limit, so the message is a chunk
// of its own.
func long(words ...string) string {
	return strings.Join(words, " ") + strings.Repeat(" filler", 110)
}

func post(conv, ts, user, text string) store.Message {
	return store.Message{Conversation: conv, TS: ts, User: user, Text: text}
}

func reply(conv, parent, ts, user, text string) store.Message {
	return store.Message{Conversation: conv, TS: ts, ThreadTS: parent, User: user, Text: text}
}

// tsOf lists a unit's message ts.
func tsOf(msgs []wire.Message) []string {
	out := []string{}
	for _, m := range msgs {
		out = append(out, m.TS)
	}
	return out
}

// convIDs lists the result conversations in order.
func convIDs(r wire.SearchResult) []string {
	out := []string{}
	for _, c := range r.Results {
		out = append(out, c.Conversation)
	}
	return out
}
