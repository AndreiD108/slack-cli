//go:build smoke

package smoke

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/test/smoke/harness"
)

// TestAttachmentSummaries posts a message with a URL and one quoting it, then
// reads Slack's link unfurl and message unfurl back as attachment summaries;
// a reaction on the first shows the compact and the full record apart.
func TestAttachmentSummaries(t *testing.T) {
	l := harness.NewLane(t)
	login := l.Doc("auth", "status")["name"].(string)
	waitFeedLive(t, l, login)

	var general string
	require.NoError(t, openArchive(t, l).QueryRowContext(t.Context(), `SELECT id FROM conversations
		WHERE team_id = ? AND json_extract(raw, '$.is_general') = 1`, harness.TeamID).Scan(&general))

	post := func(params map[string]string) string {
		t.Helper()
		params["channel"] = general
		params["unfurl_links"] = "true"
		raw, err := l.SlackCall(t.Context(), "chat.postMessage", params)
		require.NoError(t, err)
		var msg struct {
			TS string `json:"ts"`
		}
		require.NoError(t, json.Unmarshal(raw, &msg))
		require.NotEmpty(t, msg.TS)
		l.Cleanup("delete attachment probe "+msg.TS, func(ctx context.Context) error {
			_, err := l.SlackCall(ctx, "chat.delete", map[string]string{"channel": general, "ts": msg.TS})
			return err
		})
		return msg.TS
	}
	linked := post(map[string]string{"text": "smoke attachments " + l.RunID.Name("link") + " https://en.wikipedia.org/wiki/Slack_(software)"})
	var first wire.MessageReply
	require.Eventually(t, func() bool {
		decodeDoc(t, l, &first, "messages", "get", general, linked)
		return len(first.Message.Attachments) > 0
	}, 2*time.Minute, time.Second, "Slack never unfurled the link, or the message_changed event never reached the archive")
	link := first.Message.Attachments[0]
	assert.Equal(t, wire.AttachmentLink, link.Kind)
	assert.NotEmpty(t, link.Title)
	assert.NotEmpty(t, link.URL)
	assert.NotEmpty(t, link.Service)
	assert.Equal(t, []wire.Link{{URL: "https://en.wikipedia.org/wiki/Slack_(software)"}}, first.Message.Links)

	quoting := post(map[string]string{"text": "smoke attachments " + l.RunID.Name("quote") + " " + first.Message.Permalink})
	var second wire.MessageReply
	require.Eventually(t, func() bool {
		decodeDoc(t, l, &second, "messages", "get", general, quoting)
		return len(second.Message.Attachments) > 0
	}, 2*time.Minute, time.Second, "Slack never unfurled the quoted message")
	quote := second.Message.Attachments[0]
	assert.Equal(t, wire.AttachmentQuote, quote.Kind)
	assert.Equal(t, general, quote.Conversation, "a quote names the message it quotes")
	assert.Equal(t, linked, quote.TS)
	assert.Contains(t, quote.Text, l.RunID.Name("link"))
	assert.NotContains(t, quote.Text, "View original message")
	raw, err := json.Marshal(second.Message)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), `"blocks"`, "blocks never leave the daemon")
	assert.NotContains(t, string(raw), `"fallback"`, "no raw attachment field")

	_, err = l.SlackCall(t.Context(), "reactions.add", map[string]string{"channel": general, "timestamp": linked, "name": "eyes"})
	require.NoError(t, err)
	var compact, full wire.MessageList
	require.Eventually(t, func() bool {
		decodeDoc(t, l, &compact, "messages", "history", general, "--since", linked, "--limit", "5")
		i := slices.IndexFunc(compact.Items, func(m wire.Message) bool { return m.TS == linked })
		return i >= 0 && len(compact.Items[i].Reactions) == 1
	}, time.Minute, time.Second, "the reaction never reached the archive")
	decodeDoc(t, l, &full, "messages", "history", general, "--since", linked, "--limit", "5", "--full")
	i := slices.IndexFunc(compact.Items, func(m wire.Message) bool { return m.TS == linked })
	j := slices.IndexFunc(full.Items, func(m wire.Message) bool { return m.TS == linked })
	require.GreaterOrEqual(t, j, 0)
	assert.Equal(t, []wire.Reaction{{Name: "eyes", Count: 1}}, compact.Items[i].Reactions, "compact: no members")
	assert.Equal(t, []wire.Reaction{{Name: "eyes", Count: 1, Members: []string{first.Message.Author.ID}}}, full.Items[j].Reactions, "full: members")
	assert.Equal(t, compact.Items[i].Attachments, full.Items[j].Attachments, "the summary is the same either way")

	res := l.Run("search", l.RunID.Name("link"), "--full")
	assert.Equal(t, 2, res.Exit, "--full is for the message reads only")
}
