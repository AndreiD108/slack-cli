package apply

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/bus"
	"github.com/AndreiD108/slack-cli/internal/coverage"
	"github.com/AndreiD108/slack-cli/internal/store"
)

const (
	team = "T0APPLY"
	self = "U0SELF"
)

type fixture struct {
	t      *testing.T
	store  *store.Store
	app    *Applier
	target Target
	seen   []bus.Event
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	st, err := store.Open(t.Context(), store.Options{Dir: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	require.NoError(t, st.Bind(t.Context(), store.Binding{TeamID: team, Host: "a.slack.com", Login: "a", UserID: self, Generation: 1}))
	f := &fixture{t: t, store: st, target: Target{Login: "a", Workspace: "a.slack.com", TeamID: team, UserID: self, Scope: store.Scope{TeamID: team, Generation: 1}}}
	b := bus.New()
	b.Subscribe(func(e bus.Event) { f.seen = append(f.seen, e) })
	f.app = New(st, b, Slack())
	return f
}

func (f *fixture) write(fn func(tx *store.TeamTx) error) {
	f.t.Helper()
	require.NoError(f.t, f.store.WriteTeam(f.t.Context(), f.target.Scope, fn))
}

// channel stores a joined channel whose coverage reaches back to oldest and
// is stale, as after hydration.
func (f *fixture) channel(id, oldest string) {
	f.write(func(tx *store.TeamTx) error {
		if err := tx.UpsertConversation(store.Conversation{ID: id, Kind: store.KindChannel, Name: id, Joined: true}); err != nil {
			return err
		}
		ctx, db := tx.Context(), tx.SQL()
		if err := coverage.BeginPass(ctx, db, team, id, "1900000000.000000", tx.Now()); err != nil {
			return err
		}
		return coverage.FinishWindow(ctx, db, team, id, oldest, tx.Now())
	})
}

func (f *fixture) apply(kind string, v any) Result {
	f.t.Helper()
	raw, err := json.Marshal(v)
	require.NoError(f.t, err)
	res, err := f.app.Apply(f.t.Context(), f.target, Event{Kind: kind, Raw: raw})
	require.NoError(f.t, err)
	return res
}

func (f *fixture) message(conv, ts string) store.Message {
	f.t.Helper()
	m, err := f.store.Message(f.t.Context(), team, conv, ts)
	require.NoError(f.t, err)
	return m
}

func (f *fixture) coverage(conv string) coverage.Row {
	f.t.Helper()
	row, ok, err := coverage.Get(f.t.Context(), f.store.Reader(), team, conv)
	require.NoError(f.t, err)
	require.True(f.t, ok)
	return row
}

func (f *fixture) openGaps(conv string) []coverage.KnownGap {
	f.t.Helper()
	gaps, err := coverage.OpenGaps(f.t.Context(), f.store.Reader(), team)
	require.NoError(f.t, err)
	return gaps[conv]
}

func (f *fixture) checkpoint(conv, kind string) string {
	f.t.Helper()
	c, _, err := f.store.Checkpoint(f.t.Context(), team, conv, kind)
	require.NoError(f.t, err)
	return c
}

func msg(conv, ts, text string, extra ...any) map[string]any {
	m := map[string]any{"type": "message", "channel": conv, "ts": ts, "user": "U1", "text": text, "event_ts": ts}
	for i := 0; i+1 < len(extra); i += 2 {
		m[extra[i].(string)] = extra[i+1]
	}
	return m
}

func TestNewMessageIsStoredOncePublishedAfterCommit(t *testing.T) {
	f := newFixture(t)
	f.channel("C1", "1000000000.000000")
	var storedAtPublish bool
	f.app.bus.Subscribe(func(e bus.Event) {
		_, err := f.store.Message(t.Context(), team, e.Conversation, e.TS)
		storedAtPublish = err == nil
	})

	f.apply(KindMessage, msg("C1", "1700000000.000100", "hi"))
	f.apply(KindMessage, msg("C1", "1700000000.000100", "hi"))

	require.Len(t, f.seen, 1)
	assert.Equal(t, bus.Event{Kind: KindMessage, Login: "a", Workspace: "a.slack.com", TeamID: team, Conversation: "C1", TS: "1700000000.000100"},
		bus.Event{Kind: f.seen[0].Kind, Login: f.seen[0].Login, Workspace: f.seen[0].Workspace, TeamID: f.seen[0].TeamID, Conversation: f.seen[0].Conversation, TS: f.seen[0].TS})
	assert.True(t, storedAtPublish)
	m := f.message("C1", "1700000000.000100")
	assert.Equal(t, "hi", m.Text)
	assert.Equal(t, "1700000000.000100", f.checkpoint("C1", store.LiveCheckpoint))
}

func TestCreationReplayPreservesLaterReactions(t *testing.T) {
	for _, initialReaction := range []bool{false, true} {
		t.Run(map[bool]string{false: "omitted", true: "stale-snapshot"}[initialReaction], func(t *testing.T) {
			f := newFixture(t)
			f.channel("C1", "1000000000.000000")
			const ts = "1700000000.000100"
			created := msg("C1", ts, "synthetic replay")
			if initialReaction {
				created["reactions"] = []map[string]any{{"name": "wave", "users": []string{"U2"}}}
			}
			f.apply(KindMessage, created)
			item := map[string]any{"type": "message", "channel": "C1", "ts": ts}
			if initialReaction {
				f.apply(KindReactionRemoved, map[string]any{"user": "U2", "reaction": "wave", "item": item})
			}
			f.apply(KindReactionAdded, map[string]any{"user": "U2", "reaction": "eyes", "item": item})
			before, err := f.store.Journal(t.Context(), team, self)
			require.NoError(t, err)
			seen := len(f.seen)
			f.apply(KindMessage, created)
			reactions, err := f.store.Reactions(t.Context(), team, "C1", []string{ts})
			require.NoError(t, err)
			assert.Equal(t, []store.Reaction{{Name: "eyes", User: "U2"}}, reactions[ts])
			entries, err := f.store.JournalEntries(t.Context(), before.Head, 10)
			require.NoError(t, err)
			assert.Empty(t, entries)
			assert.Len(t, f.seen, seen)
		})
	}
}

func TestReplyMovesParentAndKeepsFetchedThreadFetched(t *testing.T) {
	f := newFixture(t)
	f.channel("C1", "1000000000.000000")
	f.apply(KindMessage, msg("C1", "1700000000.000100", "parent"))

	reply := msg("C1", "1700000000.000200", "r1", "thread_ts", "1700000000.000100")
	f.apply(KindMessage, reply)
	f.apply(KindMessage, reply)

	p := f.message("C1", "1700000000.000100")
	assert.Equal(t, 1, p.ReplyCount)
	assert.Equal(t, "1700000000.000200", p.LatestReply)
	assert.Equal(t, "1700000000.000100", p.ThreadTS)
	assert.Equal(t, "1700000000.000200", f.checkpoint("C1", store.RepliesCheckpoint("1700000000.000100")))
	assert.Equal(t, "1700000000.000100", f.seen[len(f.seen)-1].Thread)

	f.apply(KindMessageReplied, map[string]any{"channel": "C1", "message": map[string]any{
		"ts": "1700000000.000100", "thread_ts": "1700000000.000100", "reply_count": 3, "latest_reply": "1700000000.000400",
	}})
	p = f.message("C1", "1700000000.000100")
	assert.Equal(t, 3, p.ReplyCount)
	assert.Equal(t, "1700000000.000400", p.LatestReply)
	assert.Equal(t, "1700000000.000200", f.checkpoint("C1", store.RepliesCheckpoint("1700000000.000100")),
		"replies the store has not seen stay a thread target")
}

func TestRepliesOutOfOrderAndRepliedFirstCountOnce(t *testing.T) {
	f := newFixture(t)
	f.channel("C1", "1000000000.000000")
	const parent = "1700000000.000100"
	f.apply(KindMessage, msg("C1", parent, "parent"))
	f.apply(KindMessage, msg("C1", "1700000000.000300", "r2", "thread_ts", parent))
	f.apply(KindMessage, msg("C1", "1700000000.000200", "r1", "thread_ts", parent))
	p := f.message("C1", parent)
	assert.Equal(t, 2, p.ReplyCount, "an older reply delivered late still counts")
	assert.Equal(t, "1700000000.000300", p.LatestReply)
	assert.Equal(t, "1700000000.000300", f.checkpoint("C1", store.RepliesCheckpoint(parent)))

	replied := func(count int, latest string) {
		f.apply(KindMessageReplied, map[string]any{"channel": "C1", "message": map[string]any{
			"ts": parent, "thread_ts": parent, "reply_count": count, "latest_reply": latest,
		}})
	}
	replied(3, "1700000000.000400") // before its reply's own message event
	f.apply(KindMessage, msg("C1", "1700000000.000400", "r3", "thread_ts", parent))
	assert.Equal(t, 3, f.message("C1", parent).ReplyCount, "the reply message_replied announced is counted once")

	replied(3, "1700000000.000300")
	replied(2, "1700000000.000300")
	p = f.message("C1", parent)
	assert.Equal(t, 3, p.ReplyCount, "an older snapshot does not roll the thread back")
	assert.Equal(t, "1700000000.000400", p.LatestReply)

	f.apply(KindMessageDeleted, map[string]any{"channel": "C1", "deleted_ts": "1700000000.000400"})
	p = f.message("C1", parent)
	assert.Equal(t, 2, p.ReplyCount, "a deleted reply lowers the count")
	assert.Equal(t, "1700000000.000400", p.LatestReply, "an unfetched thread keeps its latest reply until the fetch")
}

func TestAnnouncedRepliesArrivingLateCountOnce(t *testing.T) {
	f := newFixture(t)
	f.channel("C1", "1000000000.000000")
	const parent = "1700000000.000100"
	f.apply(KindMessage, msg("C1", parent, "parent"))
	f.apply(KindMessageReplied, map[string]any{"channel": "C1", "message": map[string]any{
		"ts": parent, "thread_ts": parent, "reply_count": 2, "latest_reply": "1700000000.000300",
	}})
	f.apply(KindMessage, msg("C1", "1700000000.000200", "r1", "thread_ts", parent))
	assert.Equal(t, 2, f.message("C1", parent).ReplyCount, "an announced reply other than the latest is not counted again")
	f.apply(KindMessage, msg("C1", "1700000000.000300", "r2", "thread_ts", parent))
	p := f.message("C1", parent)
	assert.Equal(t, 2, p.ReplyCount)
	assert.Equal(t, "1700000000.000300", p.LatestReply)
}

func TestSnapshotFromBeforeDeletionDoesNotRestoreThread(t *testing.T) {
	f := newFixture(t)
	f.channel("C1", "1000000000.000000")
	const parent = "1700000000.000100"
	f.apply(KindMessage, msg("C1", parent, "parent"))
	for _, ts := range []string{"1700000000.000200", "1700000000.000300", "1700000000.000400"} {
		f.apply(KindMessage, msg("C1", ts, "r", "thread_ts", parent))
	}
	f.apply(KindMessageDeleted, map[string]any{"channel": "C1", "deleted_ts": "1700000000.000400"})
	f.apply(KindMessageReplied, map[string]any{"channel": "C1", "message": map[string]any{ // sent before the delete
		"ts": parent, "thread_ts": parent, "reply_count": 3, "latest_reply": "1700000000.000400",
	}})
	p := f.message("C1", parent)
	assert.Equal(t, 2, p.ReplyCount)
	assert.Equal(t, "1700000000.000300", p.LatestReply)
}

func TestDeletedReplyOfFetchedThreadRecountsParent(t *testing.T) {
	f := newFixture(t)
	f.channel("C1", "1000000000.000000")
	const parent = "1700000000.000100"
	f.apply(KindMessage, msg("C1", parent, "parent"))
	f.apply(KindMessage, msg("C1", "1700000000.000200", "r1", "thread_ts", parent))
	f.apply(KindMessage, msg("C1", "1700000000.000300", "r2", "thread_ts", parent))
	f.apply(KindMessageDeleted, map[string]any{"channel": "C1", "deleted_ts": "1700000000.000300"})
	p := f.message("C1", parent)
	assert.Equal(t, 1, p.ReplyCount)
	assert.Equal(t, "1700000000.000200", p.LatestReply, "the latest stored reply")

	f.apply(KindMessageDeleted, map[string]any{"channel": "C1", "deleted_ts": "1700000000.000200"})
	p = f.message("C1", parent)
	assert.Equal(t, 0, p.ReplyCount)
	assert.Empty(t, p.LatestReply)
}

func TestEditOrderAndReactionsKept(t *testing.T) {
	f := newFixture(t)
	f.channel("C1", "1000000000.000000")
	f.apply(KindMessage, msg("C1", "1700000000.000100", "v1"))
	f.apply(KindReactionAdded, map[string]any{"user": "U2", "reaction": "eyes", "item": map[string]any{"type": "message", "channel": "C1", "ts": "1700000000.000100"}})
	edit := func(text, at string) {
		f.apply(KindMessageChanged, map[string]any{"channel": "C1", "message": map[string]any{
			"ts": "1700000000.000100", "user": "U1", "text": text, "edited": map[string]any{"user": "U1", "ts": at},
		}})
	}
	edit("v3", "1700000000.000300")
	edit("v2", "1700000000.000200")

	assert.Equal(t, "v3", f.message("C1", "1700000000.000100").Text)
	var reactions int
	require.NoError(t, f.store.Reader().QueryRowContext(t.Context(), "SELECT COUNT(*) FROM reactions WHERE team_id = ?", team).Scan(&reactions))
	assert.Equal(t, 1, reactions, "an edit without a reactions field keeps them")
	assert.Equal(t, []string{KindMessage, KindReactionAdded, KindMessageChanged}, kinds(f.seen))
}

func TestReactionsAddRemoveDuplicate(t *testing.T) {
	f := newFixture(t)
	f.channel("C1", "1000000000.000000")
	f.apply(KindMessage, msg("C1", "1700000000.000100", "v1"))
	r := map[string]any{"user": "U2", "reaction": "eyes", "item": map[string]any{"type": "message", "channel": "C1", "ts": "1700000000.000100"}}
	f.apply(KindReactionAdded, r)
	f.apply(KindReactionAdded, r)
	f.apply(KindReactionRemoved, r)
	f.apply(KindReactionRemoved, r)
	f.apply(KindReactionAdded, map[string]any{"user": "U2", "reaction": "eyes", "item": map[string]any{"type": "file", "file": "F1"}})
	assert.Equal(t, []string{KindMessage, KindReactionAdded, KindReactionRemoved}, kinds(f.seen))
}

func TestUnknownMessageOpensGapInsteadOfRow(t *testing.T) {
	f := newFixture(t)
	f.channel("C1", "1600000000.000000")
	f.apply(KindMessageDeleted, map[string]any{"channel": "C1", "deleted_ts": "1700000000.000100"})
	f.apply(KindReactionAdded, map[string]any{"user": "U2", "reaction": "eyes", "item": map[string]any{"type": "message", "channel": "C1", "ts": "1700000000.000500"}})
	f.apply(KindMessageChanged, map[string]any{"channel": "C1", "message": map[string]any{"ts": "1500000000.000100", "text": "older than coverage"}})

	_, err := f.store.Message(t.Context(), team, "C1", "1700000000.000100")
	require.ErrorIs(t, err, store.ErrNotFound)
	gaps := f.openGaps("C1")
	require.Len(t, gaps, 2, "the edit older than coverage is left to hydration")
	assert.Equal(t, "1700000000.000100", gaps[0].From)
	assert.Equal(t, coverage.ReasonUnknownMessage, gaps[0].Reason)
	assert.Equal(t, coverage.Gap, f.coverage("C1").State)
	assert.Empty(t, f.seen)
}

func TestDeleteMakesTombstone(t *testing.T) {
	f := newFixture(t)
	f.channel("C1", "1000000000.000000")
	f.apply(KindMessage, msg("C1", "1700000000.000100", "v1"))
	f.apply(KindMessageDeleted, map[string]any{"channel": "C1", "deleted_ts": "1700000000.000100"})
	f.apply(KindMessageDeleted, map[string]any{"channel": "C1", "deleted_ts": "1700000000.000100"})
	f.apply(KindMessage, msg("C1", "1700000000.000100", "v1"))
	assert.True(t, f.message("C1", "1700000000.000100").Deleted)
	assert.Equal(t, []string{KindMessage, KindMessageDeleted}, kinds(f.seen))
	assert.Empty(t, f.openGaps("C1"))
}

func TestMembershipEventsOnlyMoveOwnMembership(t *testing.T) {
	f := newFixture(t)
	f.write(func(tx *store.TeamTx) error {
		return tx.UpsertConversation(store.Conversation{ID: "C2", Kind: store.KindChannel, Name: "c2"})
	})
	f.apply("member_joined_channel", map[string]any{"user": "U9", "channel": "C2"})
	c, err := f.store.Conversation(t.Context(), team, "C2")
	require.NoError(t, err)
	assert.False(t, c.Joined)

	f.apply("member_joined_channel", map[string]any{"user": self, "channel": "C2"})
	f.apply("channel_rename", map[string]any{"channel": map[string]any{"id": "C2", "name": "renamed"}})
	c, err = f.store.Conversation(t.Context(), team, "C2")
	require.NoError(t, err)
	assert.True(t, c.Joined)
	assert.Equal(t, "renamed", c.Name)
	assert.Equal(t, coverage.Hydrating, f.coverage("C2").State)

	f.apply("channel_left", map[string]any{"channel": "C2"})
	c, err = f.store.Conversation(t.Context(), team, "C2")
	require.NoError(t, err)
	assert.False(t, c.Joined)
	assert.Equal(t, []string{"member_joined_channel", "member_joined_channel", "channel_rename", "channel_left"}, kinds(f.seen))
}

func TestUnknownConversationIsReportedNotStored(t *testing.T) {
	f := newFixture(t)
	res := f.apply(KindMessage, msg("C404", "1700000000.000100", "hi"))
	assert.Equal(t, "C404", res.Unknown)
	res = f.apply("channel_left", map[string]any{"channel": "C404"})
	assert.Equal(t, "C404", res.Unknown)
	assert.Empty(t, f.seen)

	res = f.apply("im_open", map[string]any{"user": "U7", "channel": "D1"})
	assert.Empty(t, res.Unknown)
	d, err := f.store.Conversation(t.Context(), team, "D1")
	require.NoError(t, err)
	assert.Equal(t, store.KindDM, d.Kind)
	assert.Equal(t, "U7", d.DMUserID)
	assert.True(t, d.Joined)
}

func TestUserChangeAndUnhandledKind(t *testing.T) {
	f := newFixture(t)
	f.apply(KindUserChange, map[string]any{"user": map[string]any{"id": "U5", "name": "five", "profile": map[string]any{"display_name": "Five"}}})
	var name string
	require.NoError(t, f.store.Reader().QueryRowContext(t.Context(), "SELECT display_name FROM users WHERE team_id = ? AND id = 'U5'", team).Scan(&name))
	assert.Equal(t, "Five", name)

	_, err := f.app.Apply(t.Context(), f.target, Event{Kind: "user_typing", Raw: json.RawMessage(`{}`)})
	require.ErrorIs(t, err, ErrUnhandled)
	assert.False(t, f.app.Handles("user_typing"))
	assert.Panics(t, func() { Slack().Register(KindMessage, newMessage) })
}

func kinds(events []bus.Event) []string {
	out := make([]string, len(events))
	for i, e := range events {
		out[i] = e.Kind
	}
	return out
}
