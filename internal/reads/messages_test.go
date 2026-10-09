package reads

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/store"
)

func msgTS(m wire.Message) string { return m.TS }

// threaded adds to the seed: a thread on ts(8) with replies ts(9), ts(10)
// (also sent to the channel), ts(11); ts(7) deleted.
func threaded(t *testing.T) (*Reader, Scope) {
	t.Helper()
	r, s := seeded(t)
	write(t, r.Store, func(tx *store.TeamTx) error {
		msgs := []store.Message{
			{Conversation: "C1", TS: ts(8), ThreadTS: ts(8), User: "U2", Text: "message 8", ReplyCount: 3, LatestReply: ts(11)},
			{Conversation: "C1", TS: ts(9), ThreadTS: ts(8), User: "U1", Text: "reply 9"},
			{Conversation: "C1", TS: ts(10), ThreadTS: ts(8), User: "U1", Subtype: "thread_broadcast", Text: "reply 10"},
			{Conversation: "C1", TS: ts(11), ThreadTS: ts(8), User: "U2", Text: "reply 11"},
		}
		for _, m := range msgs {
			if _, err := tx.WriteMessage(m, nil, nil); err != nil {
				return err
			}
		}
		_, err := tx.DeleteMessage("C1", ts(7), "")
		return err
	})
	return r, s
}

func TestHistoryNewestFirstPagedAndBounded(t *testing.T) {
	r, s := threaded(t)
	ctx := t.Context()
	var paged []string
	q := wire.HistoryQuery{Conversation: "C1", Limit: 3}
	for range 5 {
		page, err := r.History(ctx, s, q)
		require.NoError(t, err)
		paged = append(paged, ids(page.Items, msgTS)...)
		if page.NextCursor == "" {
			break
		}
		q.Cursor = page.NextCursor
	}
	assert.Equal(t, []string{ts(10), ts(8), ts(6), ts(5), ts(4), ts(3), ts(2), ts(1)}, paged,
		"top level plus the broadcast reply; plain replies and the tombstone left out")

	bounded, err := r.History(ctx, s, wire.HistoryQuery{Conversation: "C1", Since: ts(3), Until: ts(5), Limit: 10})
	require.NoError(t, err)
	assert.Equal(t, []string{ts(5), ts(4), ts(3)}, ids(bounded.Items, msgTS), "since and until are inclusive")
	require.Len(t, bounded.Freshness, 1)
	assert.Equal(t, wire.ScopeConversation, bounded.Freshness[0].Scope)
	assert.Equal(t, "C1", bounded.Freshness[0].Conversation)

	first, err := r.History(ctx, s, wire.HistoryQuery{Conversation: "C1", Limit: 1})
	require.NoError(t, err)
	_, err = r.History(ctx, s, wire.HistoryQuery{Conversation: "D1", Limit: 1, Cursor: first.NextCursor})
	assert.Equal(t, failure.Usage, failure.From(err).Class, "a cursor from another conversation is refused")
	_, err = r.Replies(ctx, s, wire.RepliesQuery{Conversation: "C1", ThreadTS: ts(8), Limit: 1, Cursor: first.NextCursor})
	assert.Equal(t, failure.Usage, failure.From(err).Class, "a history cursor is refused by threads replies")

	_, err = r.History(ctx, s, wire.HistoryQuery{Conversation: "general", Limit: 1})
	f := failure.From(err)
	assert.Equal(t, failure.NotFound, f.Class)
	assert.Contains(t, f.NextStep, "conversations resolve general")
}

func TestMessageGetShowsTombstone(t *testing.T) {
	r, s := threaded(t)
	ctx := t.Context()
	got, err := r.Message(ctx, s, wire.MessageQuery{Conversation: "C1", TS: ts(7)})
	require.NoError(t, err)
	assert.True(t, got.Message.Deleted)
	assert.Empty(t, got.Message.Text)

	reply, err := r.Message(ctx, s, wire.MessageQuery{Conversation: "C1", TS: ts(9)})
	require.NoError(t, err)
	assert.Equal(t, ts(8), reply.Message.ThreadTS)
	assert.Equal(t, "https://acme.slack.com/archives/C1/p1700000009000100?thread_ts="+ts(8)+"&cid=C1", reply.Message.Permalink)

	_, err = r.Message(ctx, s, wire.MessageQuery{Conversation: "C1", TS: ts(30)})
	f := failure.From(err)
	assert.Equal(t, failure.NotFound, f.Class)
	assert.Contains(t, f.NextStep, "slack-cli messages history C1")
}

func TestRepliesParentFirstThenPaged(t *testing.T) {
	r, s := threaded(t)
	ctx := t.Context()
	first, err := r.Replies(ctx, s, wire.RepliesQuery{Conversation: "C1", ThreadTS: ts(8), Limit: 2})
	require.NoError(t, err)
	assert.Equal(t, []string{ts(8), ts(9), ts(10)}, ids(first.Items, msgTS), "parent, then the first two replies")
	require.Len(t, first.Freshness, 2)
	assert.Equal(t, wire.ScopeReadMarkers, first.Freshness[1].Scope)
	fr := first.Freshness[0]
	assert.Equal(t, wire.ScopeThread, fr.Scope)
	assert.Equal(t, ts(8), fr.ThreadTS)
	assert.True(t, fr.RepliesPending, "no replies checkpoint yet")

	next, err := r.Replies(ctx, s, wire.RepliesQuery{Conversation: "C1", ThreadTS: ts(8), Limit: 2, Cursor: first.NextCursor})
	require.NoError(t, err)
	assert.Equal(t, []string{ts(11)}, ids(next.Items, msgTS), "later pages carry no parent")
	assert.Empty(t, next.NextCursor)

	byReply, err := r.Replies(ctx, s, wire.RepliesQuery{Conversation: "C1", ThreadTS: ts(11), Limit: 10})
	require.NoError(t, err)
	assert.Equal(t, []string{ts(8), ts(9), ts(10), ts(11)}, ids(byReply.Items, msgTS), "a reply ts selects its thread")
	_, err = r.Replies(ctx, s, wire.RepliesQuery{Conversation: "C1", ThreadTS: ts(8), Limit: 2, Cursor: wire.Cursor{
		Command: wire.CommandThreadsReplies, Scope: "C1/" + ts(5), After: ts(9),
	}.Encode()})
	assert.Equal(t, failure.Usage, failure.From(err).Class, "a cursor from another thread is refused")

	write(t, r.Store, func(tx *store.TeamTx) error {
		return tx.SetCheckpoint("C1", store.RepliesCheckpoint(ts(8)), ts(11))
	})
	done, err := r.Replies(ctx, s, wire.RepliesQuery{Conversation: "C1", ThreadTS: ts(8), Limit: 10})
	require.NoError(t, err)
	assert.False(t, done.Freshness[0].RepliesPending, "fetched up to latest_reply")
}

func TestMessageRecordRendering(t *testing.T) {
	r, s := seeded(t)
	ctx := t.Context()
	blocks := `[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[` +
		`{"type":"user","user_id":"U3"},{"type":"user","user_id":"U1"},{"type":"link","url":"https://y.test"}]}]}]`
	write(t, r.Store, func(tx *store.TeamTx) error {
		_, err := tx.WriteMessage(store.Message{
			Conversation: "D1", TS: ts(1), User: "B1", EditedTS: ts(2),
			Text:   "hi <@U1> see <#C1|old-name> <https://x.test|site> <!here> <!subteam^S1|@devs> <https://x.test>",
			Blocks: json.RawMessage(blocks),
			Raw:    json.RawMessage(`{"bot_profile":{"name":"Deploy Bot"},"attachments":[{"text":"a"}]}`),
		}, []store.Reaction{{Name: "thumbsup", User: "U1"}, {Name: "eyes", User: "U2"}, {Name: "thumbsup", User: "U2"}},
			[]store.File{{ID: "F1", Title: "Report", Mimetype: "application/pdf", Size: 10}})
		return err
	})
	got, err := r.Message(ctx, s, wire.MessageQuery{Conversation: "D1", TS: ts(1), Full: true})
	require.NoError(t, err)
	m := got.Message
	assert.Equal(t, wire.MemberRef{ID: "B1", Name: "Deploy Bot"}, m.Author, "bot posts name the bot profile")
	assert.Equal(t, []wire.Mention{
		{Type: wire.MentionUser, ID: "U1", Name: "Ana"},
		{Type: wire.MentionChannel, ID: "C1", Name: "general"},
		{Type: wire.MentionBroadcast, ID: "here"},
		{Type: wire.MentionUsergroup, ID: "S1", Name: "devs"},
		{Type: wire.MentionUser, ID: "U3", Name: "bob"},
	}, m.Mentions, "text then blocks, each once; stored names win over labels")
	assert.Equal(t, []wire.Link{{URL: "https://x.test", Label: "site"}, {URL: "https://y.test"}}, m.Links)
	assert.Equal(t, []wire.Reaction{
		{Name: "thumbsup", Count: 2, Members: []string{"U1", "U2"}},
		{Name: "eyes", Count: 1, Members: []string{"U2"}},
	}, m.Reactions)
	assert.Equal(t, []wire.File{{ID: "F1", Name: "Report", Title: "Report", Mimetype: "application/pdf", Size: 10}}, m.Files, "title when no name")
	assert.Equal(t, ts(2), m.EditedTS)
	assert.Equal(t, []wire.Attachment{{Kind: wire.AttachmentCard, Text: "a"}}, m.Attachments)
	assert.Equal(t, "https://acme.slack.com/archives/D1/p1700000001000100", m.Permalink)

	compact, err := r.Message(ctx, s, wire.MessageQuery{Conversation: "D1", TS: ts(1)})
	require.NoError(t, err)
	assert.Equal(t, []wire.Reaction{{Name: "thumbsup", Count: 2}, {Name: "eyes", Count: 1}}, compact.Message.Reactions, "compact: no members")
	assert.Equal(t, []wire.File{{ID: "F1", Name: "Report", Mimetype: "application/pdf", Size: 10}}, compact.Message.Files, "compact: no title")
	assert.Equal(t, m.Attachments, compact.Message.Attachments, "the summary is the same either way")
	assert.Equal(t, m.Text, compact.Message.Text)

	write(t, r.Store, func(tx *store.TeamTx) error {
		_, err := tx.WriteMessage(store.Message{
			Conversation: "D1", TS: ts(2), User: "B1",
			Blocks: json.RawMessage(`[{"type":"section","text":{"type":"mrkdwn","text":"ping <@U2> <https://z.test|z>"}}]`),
		}, nil, nil)
		return err
	})
	blockOnly, err := r.Message(ctx, s, wire.MessageQuery{Conversation: "D1", TS: ts(2)})
	require.NoError(t, err)
	assert.Equal(t, []wire.Mention{{Type: wire.MentionUser, ID: "U2", Name: "Bob"}}, blockOnly.Message.Mentions,
		"mrkdwn text objects inside blocks")
	assert.Equal(t, []wire.Link{{URL: "https://z.test", Label: "z"}}, blockOnly.Message.Links)
	assert.Equal(t, "ping <@U2> <https://z.test|z>", blockOnly.Message.Text, "empty text falls back to the blocks")

	plain, err := r.Message(ctx, s, wire.MessageQuery{Conversation: "C1", TS: ts(1)})
	require.NoError(t, err)
	assert.Equal(t, wire.MemberRef{ID: "U2", Name: "Bob"}, plain.Message.Author)
	assert.Nil(t, plain.Message.Attachments)
	b, err := json.Marshal(plain.Message)
	require.NoError(t, err)
	assert.NotContains(t, string(b), `"blocks"`, "blocks never leave the daemon")
}
