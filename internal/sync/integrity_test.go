package sync

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/fakeslack"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
	"github.com/AndreiD108/slack-cli/internal/store"
)

func TestCrawlWritesOnlyUnderItsOwnGeneration(t *testing.T) {
	e := newEnv(t)
	c := e.crawl(1)
	e.login.generation = 2
	require.NoError(t, e.store.Bind(t.Context(), store.Binding{
		TeamID: testTeam, Host: "sim.slack.com", Login: "sim", UserID: testUser, Generation: 2,
	}))
	err := c.write(t.Context(), func(tx *store.TeamTx) error {
		return tx.SetCheckpoint("C1", store.HistoryCheckpoint, "{}")
	})
	require.ErrorIs(t, err, store.ErrStaleGeneration, "a page fetched before the re-login never commits")
	require.NoError(t, e.crawl(1).write(t.Context(), func(tx *store.TeamTx) error {
		return tx.SetCheckpoint("C1", store.HistoryCheckpoint, "{}")
	}), "the replacement crawl writes")
}

func TestOlderReplayKeepsNewerReactions(t *testing.T) {
	e := newEnv(t)
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C1", Kind: "channel", Member: true})
	c := e.run(1)
	msg := func(edited, reaction string) *slackapi.Message {
		var m slackapi.Message
		require.NoError(t, json.Unmarshal([]byte(`{"type":"message","ts":"1700000000.000001","user":"U0SELF","text":"v`+edited+
			`","edited":{"ts":"170000000`+edited+`.000000"},"reactions":[{"name":"`+reaction+`","users":["U0SELF"]}]}`), &m))
		return &m
	}
	write := func(m *slackapi.Message) {
		require.NoError(t, c.write(t.Context(), func(tx *store.TeamTx) error { return writeMessage(tx, "C1", m) }))
	}
	write(msg("2", "newer"))
	write(msg("1", "older"))
	assert.Equal(t, 1, e.count("SELECT COUNT(*) FROM reactions WHERE name = 'newer'"))
	assert.Equal(t, 0, e.count("SELECT COUNT(*) FROM reactions WHERE name = 'older'"))
}

func TestRejoinStartsNewWindowPass(t *testing.T) {
	e := newEnv(t)
	created := e.now.Add(-days(200)).Unix()
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C1", Kind: "channel", Member: true, Created: created})
	e.postSpread("C1", testUser, 1500, days(29), time.Hour)

	first := e.crawl(1)
	b := &bootstrap{c: first}
	for done := false; !done; {
		var err error
		done, err = b.Step(t.Context())
		require.NoError(t, err)
	}
	done, err := (&history{c: first, conversation: "C1", created: created, class: ClassWindow}).Step(t.Context())
	require.NoError(t, err)
	require.False(t, done, "left mid-window")

	rejoin(t, e.store, "C1")
	e.ws.Post("C1", fakeslack.SimMessage{TS: e.ago(-time.Minute, 7777), User: testUser, Text: "while away"})
	e.run(1)
	assert.Equal(t, 1501, e.messages("C1"), "the new pass starts at now, not at the saved window top")
}

func TestHistoryWaitsForVerifiedIdentity(t *testing.T) {
	e := newEnv(t)
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C1", Kind: "channel", Member: true})
	e.run(1)
	before := len(e.historyCalls(""))
	rejoin(t, e.store, "C1")

	e.ws.UserID = "U0OTHER"
	c := e.crawl(2)
	runSched(t, c.sched, func() bool {
		last := c.sched.Snapshot().LastError
		return last != nil && last.Unit == "bootstrap"
	})
	assert.Len(t, e.historyCalls(""), before, "a hydrating conversation waits for auth.test")
}

func TestRepeatedRepliesCursorKeepsThreadPending(t *testing.T) {
	e := newEnv(t)
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C1", Kind: "channel", Member: true, Created: e.now.Add(-days(5)).Unix()})
	parent := e.ago(days(2), 1)
	e.ws.Post("C1", fakeslack.SimMessage{TS: parent, User: testUser})
	e.ws.Reply("C1", parent, fakeslack.SimMessage{TS: e.ago(days(1), 2), User: testUser})
	e.srv.Handle("conversations.replies", func(fakeslack.Request) (int, []byte) {
		return http.StatusOK, []byte(`{"ok":true,"messages":[],"has_more":true,"response_metadata":{"next_cursor":"same"}}`)
	})
	c := e.crawl(1)
	runSched(t, c.sched, func() bool {
		last := c.sched.Snapshot().LastError
		return last != nil && last.Unit == "history/C1"
	})
	assert.Contains(t, c.sched.Snapshot().LastError.Message, "twice")
	_, ok, err := e.store.Checkpoint(t.Context(), testTeam, "C1", store.RepliesCheckpoint(parent))
	require.NoError(t, err)
	assert.False(t, ok, "the thread is not recorded as fetched")
}

func TestUsersDrainEveryStoredAuthor(t *testing.T) {
	e := newEnv(t)
	e.ws.AddUnlistedUser("U7")
	e.ws.AddUnlistedUser("U8")
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C1", Kind: "channel", Member: true})
	c := e.run(1)
	require.NoError(t, c.write(t.Context(), func(tx *store.TeamTx) error {
		for i, u := range []string{"U7", "U8", "U404"} {
			if _, err := tx.UpsertMessage(store.Message{Conversation: "C1", TS: e.ago(time.Hour, i), User: u}); err != nil {
				return err
			}
		}
		return nil
	}))
	u := &users{c: c}
	for done, n := false, 0; !done; n++ {
		require.Less(t, n, 10)
		var err error
		done, err = u.Step(t.Context())
		require.NoError(t, err)
	}
	assert.Equal(t, 2, e.count("SELECT COUNT(*) FROM users WHERE id IN ('U7', 'U8')"))
	assert.Len(t, e.srv.RequestsFor("users.info"), 3, "each author is asked once")
}
