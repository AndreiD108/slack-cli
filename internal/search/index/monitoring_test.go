package index

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/normalize"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// card is a bot's raw message carrying one alert card.
// card is a bot's alert card as the store holds it after normalize.Message.
func card(conv, at, title string) store.Message {
	raw, _ := json.Marshal(map[string]any{"bot_id": "B1", "username": "alertbot", "text": "", "attachments": []map[string]any{{
		"title": title, "title_link": "https://alerts.example.test/" + at, "text": "*Severity:* critical",
		"fields": []map[string]string{{"title": "namespace", "value": "kube-system"}},
	}}})
	return written(conv, at, "B1", raw, true)
}

// written maps a Slack message's JSON to the row apply would write.
func written(conv, at, user string, raw json.RawMessage, botPost bool) store.Message {
	c := normalize.Message(raw)
	return store.Message{
		Conversation: conv, TS: at, User: user, Text: c.Text, BotName: c.BotName,
		Attachments: normalize.AttachmentsJSON(c.Attachments), BotPost: botPost,
	}
}

func TestAttachmentsRenderAndEmptyMessagesAreNotChunked(t *testing.T) {
	f := newFixture(t)
	link, _ := json.Marshal(map[string]any{"user": "U1", "text": "see this", "attachments": []map[string]any{{
		"title": "Docs", "original_url": "https://docs.example.test/", "service_name": "docs.example.test", "text": "The docs",
	}}})
	imageOnly, _ := json.Marshal(map[string]any{"bot_id": "B1", "attachments": []map[string]any{{"image_url": "https://x/pic.png"}}})
	f.add(
		card("C1", ts(1), "[FIRING:1] HighErrorRate"),
		written("C1", ts(2), "U1", link, false),
		store.Message{Conversation: "C1", TS: ts(3), User: "U2", Text: ""},
		written("C1", ts(4), "B1", imageOnly, true),
		store.Message{Conversation: "C1", TS: ts(5), User: "U1", Text: "after"},
	)
	f.drain()
	f.requireCovered()
	// Short timeline messages grow by their neighbours, so check lines.
	chunks := f.chunks("C1")
	first := chunks["timeline/"+ts(1)+"/0"].Text
	assert.Contains(t, first, "@alertbot:\n[FIRING:1] HighErrorRate\n*Severity:* critical\nnamespace: kube-system\n",
		"a bot's name comes from raw; card title, text, and fields render")
	assert.Contains(t, first, "@Ana: see this\nDocs\nThe docs\n@Ana: after", "empty messages leave no line")
	assert.NotContains(t, keys(chunks), "timeline/"+ts(3)+"/0", "an empty message has no chunk")
	assert.NotContains(t, keys(chunks), "timeline/"+ts(4)+"/0", "an attachment with no content renders to nothing")
	assert.Zero(t, f.count("SELECT COUNT(*) FROM chunk_messages WHERE ts IN (?, ?)", ts(3), ts(4)),
		"empty messages are members of no chunk")
	f.requireMatchesRebuild("C1")
}

// TestEmptyPagesDoNotEndTheTimelineWalk: whole pages of messages that render
// to nothing sit between two spoken messages; the walk must page past them
// (rows, not rendered messages, decide exhaustion) so an incremental change
// sees the same neighbours a rebuild does.
func TestEmptyPagesDoNotEndTheTimelineWalk(t *testing.T) {
	defer func(n int) { pageSize = n }(pageSize)
	pageSize = 3
	f := newFixture(t)
	empty := func(at string) store.Message { return store.Message{Conversation: "C1", TS: at, User: "U2", Text: ""} }
	f.add(post("C1", ts(1), "U1", "first words"))
	f.add(empty(ts(2)), empty(ts(3)), empty(ts(4)), empty(ts(5)), empty(ts(6)), empty(ts(7)), empty(ts(8)))
	f.add(post("C1", ts(9), "U1", "last words"))
	f.drain()
	f.requireCovered()
	f.add(post("C1", ts(10), "U1", "an edit's neighbour"))
	f.add(empty(ts(11)), empty(ts(12)), empty(ts(13)), empty(ts(14)))
	f.drain()
	chunks := f.chunks("C1")
	require.Len(t, chunks, 3, "each short message seeds a chunk")
	for _, at := range []string{ts(1), ts(9), ts(10)} {
		assert.Equal(t, ts(1)+":1,"+ts(9)+":1,"+ts(10)+":1", chunks["timeline/"+at+"/0"].Members,
			"the chunk seeded at %s grows across the empty pages to every spoken neighbour", at)
	}
	f.requireMatchesRebuild("C1")
}

func TestMonitoringRule(t *testing.T) {
	for _, c := range []struct {
		messages, bots int
		want           bool
	}{
		{99, 99, false}, {100, 100, true}, {100, 95, true}, {100, 94, false}, {1000, 950, true}, {1000, 949, false},
	} {
		assert.Equal(t, c.want, monitoring(c.messages, c.bots), "%d of %d", c.bots, c.messages)
	}
}

// alerts writes n alert cards to conv from ts index from.
func (f *fixture) alerts(conv string, from, n int) {
	f.t.Helper()
	var msgs []store.Message
	for i := from; i < from+n; i++ {
		msgs = append(msgs, card(conv, ts(i), fmt.Sprintf("[FIRING:%d] HighErrorRate", i)))
	}
	f.add(msgs...)
}

func (f *fixture) tierOf(conv string) store.Tier {
	f.t.Helper()
	c, err := f.st.Conversation(f.t.Context(), team, conv)
	require.NoError(f.t, err)
	return c.Tier()
}

func (f *fixture) match(table, word string) int {
	return f.count("SELECT COUNT(*) FROM " + table + " WHERE " + table + " MATCH '" + word + "'")
}

func TestCardOnlyChannelBecomesMonitoringAndBackOnHumanTalk(t *testing.T) {
	f := newFixture(t)
	f.alerts("C1", 1, 99)
	f.drain()
	assert.Equal(t, store.TierJoined, f.tierOf("C1"), "below the minimum the rule never applies")
	assert.Equal(t, 99, f.match("chunks_fts_joined", "HighErrorRate"))
	assert.Len(t, f.takeBacklog(), 99)

	f.alerts("C1", 100, 1)
	f.drain()
	f.requireCovered()
	assert.Equal(t, store.TierMonitoring, f.tierOf("C1"))
	assert.Equal(t, 100, f.match("chunks_fts_monitoring", "HighErrorRate"))
	assert.Zero(t, f.match("chunks_fts_joined", "HighErrorRate"))
	backlog := f.takeBacklog()
	require.Len(t, backlog, 99, "the moved chunks lose their vectors; the new one never had one")
	for _, b := range backlog {
		assert.Equal(t, "remove", b.Op)
	}

	// Six human messages take the share under 95%: back to the membership tier.
	var talk []store.Message
	for i := 101; i < 107; i++ {
		talk = append(talk, post("C1", ts(i), "U1", "is this real"))
	}
	f.add(talk...)
	f.drain()
	f.requireCovered()
	assert.Equal(t, store.TierJoined, f.tierOf("C1"))
	assert.Equal(t, 106, f.count("SELECT COUNT(*) FROM chunks WHERE tier = 'joined'"))
	assert.Zero(t, f.match("chunks_fts_monitoring", "HighErrorRate"))
	backlog = f.takeBacklog()
	assert.Len(t, backlog, 106, "every chunk is queued for embedding")
	for _, b := range backlog {
		assert.Equal(t, "add", b.Op)
	}
	f.requireMatchesRebuild("C1")
}

func TestMonitoringOverrideMovesTheTier(t *testing.T) {
	f := newFixture(t)
	f.add(post("C2", ts(1), "U1", "zebra crossing"), post("C2", ts(2), "U2", "zebra again"))
	f.drain()
	f.takeBacklog()
	assert.Equal(t, 2, f.match("chunks_fts_unjoined", "zebra"))
	set := func(m store.Monitoring) {
		f.write(func(tx *store.TeamTx) error {
			_, err := tx.SetMonitoring("C2", m)
			return err
		})
		f.drain()
	}
	set(store.MonitoringOn)
	assert.Equal(t, 2, f.match("chunks_fts_monitoring", "zebra"))
	assert.Zero(t, f.match("chunks_fts_unjoined", "zebra"))
	for _, b := range f.takeBacklog() {
		assert.Equal(t, "remove", b.Op)
	}
	// Membership stays orthogonal: joining a monitoring channel moves nothing.
	f.write(func(tx *store.TeamTx) error {
		_, err := tx.SetMembership("C2", true)
		return err
	})
	f.drain()
	assert.Equal(t, 2, f.match("chunks_fts_monitoring", "zebra"))
	assert.Empty(t, f.takeBacklog())
	// A new message in a monitoring channel is chunked there without a backlog row.
	f.add(post("C2", ts(3), "U1", "zebra three"))
	f.drain()
	assert.Equal(t, 3, f.match("chunks_fts_monitoring", "zebra"))
	assert.Empty(t, f.takeBacklog())

	set(store.MonitoringOff)
	assert.Equal(t, 3, f.match("chunks_fts_joined", "zebra"))
	backlog := f.takeBacklog()
	assert.Len(t, backlog, 3)
	for _, b := range backlog {
		assert.Equal(t, "add", b.Op)
	}
	f.requireCovered()
}
