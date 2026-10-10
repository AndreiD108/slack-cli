//go:build smoke

package smoke

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/test/smoke/harness"
)

// TestSearch posts a thread and a top-level message carrying a run-unique
// word to a run-id channel, then searches for the word once it is indexed:
// plain, by --channel, by --user, and by --since/--until. Each search finds
// the three messages grouped under the channel as a thread and a run; a
// filter that excludes them is no_match with the filtered scope's freshness
// in one summary block; --limit 1 keeps one unit.
func TestSearch(t *testing.T) {
	l := harness.NewLane(t)
	login := l.Doc("auth", "status")["name"].(string)
	waitFeedLive(t, l, login)
	db := openArchive(t, l)
	var self, general string
	require.NoError(t, db.QueryRowContext(t.Context(),
		`SELECT user_id FROM login_bindings WHERE team_id = ?`, harness.TeamID).Scan(&self))
	require.NoError(t, db.QueryRowContext(t.Context(), `SELECT id FROM conversations
		WHERE team_id = ? AND json_extract(raw, '$.is_general') = 1`, harness.TeamID).Scan(&general))

	name := l.RunID.Name("search")
	created, err := l.SlackCall(t.Context(), "conversations.create", map[string]string{"name": name})
	require.NoError(t, err)
	var channel struct {
		Channel struct {
			ID string `json:"id"`
		} `json:"channel"`
	}
	require.NoError(t, json.Unmarshal(created, &channel))
	id := channel.Channel.ID
	require.NotEmpty(t, id)
	l.Cleanup("archive channel "+id, func(ctx context.Context) error { return l.ArchiveChannel(ctx, id) })

	word := "srch" + string(l.RunID)[strings.LastIndex(string(l.RunID), "-")+1:]
	post := func(params map[string]string) string {
		t.Helper()
		params["channel"] = id
		raw, err := l.SlackCall(t.Context(), "chat.postMessage", params)
		require.NoError(t, err)
		var msg struct {
			TS string `json:"ts"`
		}
		require.NoError(t, json.Unmarshal(raw, &msg))
		require.NotEmpty(t, msg.TS)
		return msg.TS
	}
	parent := post(map[string]string{"text": "smoke search parent " + word})
	reply := post(map[string]string{"thread_ts": parent, "text": "smoke search reply " + word})
	single := post(map[string]string{"text": "smoke search single " + word})

	var res wire.SearchResult
	require.Eventually(t, func() bool {
		decodeDoc(t, l, &res, "search", word)
		return isSubset([]string{parent, reply, single}, hitTS(res))
	}, 2*time.Minute, 2*time.Second, "the posted messages never became searchable")
	assertFound := func(res wire.SearchResult, filter string) {
		t.Helper()
		require.Len(t, res.Results, 1, filter)
		got := res.Results[0]
		assert.Equal(t, id, got.Conversation, filter)
		assert.Equal(t, "channel", got.Kind, filter)
		assert.Equal(t, name, got.Name, filter)
		assert.Subset(t, hitTS(res), []string{parent, reply, single}, filter)
		var thread, run bool
		for _, u := range units(res) {
			switch u.Kind {
			case wire.UnitThread:
				thread = thread || u.ThreadTS == parent && u.Messages[0].TS == parent && len(u.Messages) == 2
				assert.Equal(t, wire.SearchPosition{From: 1, To: 2, Of: 2}, u.Position, "%s: the whole thread", filter)
				assert.Nil(t, u.Parent, "%s: the span holds the parent", filter)
			case wire.UnitRun:
				for _, m := range u.Messages {
					run = run || m.TS == single
				}
			}
		}
		assert.True(t, thread, "%s: one thread unit, parent first, then the reply", filter)
		assert.True(t, run, "%s: the top-level message in a run unit", filter)
		for _, m := range units(res)[0].Messages {
			assert.Equal(t, self, m.Author.ID, filter)
			assert.NotEmpty(t, m.Permalink, filter)
		}
		assert.Contains(t, freshnessConversations(res), id, filter)
	}
	assertFound(res, "plain")

	decodeDoc(t, l, &res, "search", word, "--channel", "#"+name)
	assertFound(res, "--channel")
	decodeDoc(t, l, &res, "search", word, "--user", self)
	assertFound(res, "--user")
	decodeDoc(t, l, &res, "search", word, "--since", parent, "--until", single)
	assertFound(res, "--since/--until")

	sec, err := strconv.ParseFloat(parent, 64)
	require.NoError(t, err)
	// A fresh value per decode: decoding into a used one keeps fields the
	// summary block omits, such as conversation.
	res = wire.SearchResult{}
	decodeDoc(t, l, &res, "search", word, "--until", strconv.FormatInt(int64(sec)-1, 10))
	assert.Equal(t, wire.SearchNoMatch, res.Status, "--until before the posts")
	assert.Empty(t, res.Results)
	require.Len(t, res.Freshness, 1, "no_match reports the searched scope in one block")
	assert.Greater(t, res.Freshness[0].Count, 1)
	assert.Empty(t, res.Freshness[0].Conversation)
	decodeDoc(t, l, &res, "search", word, "--channel", general)
	assert.Equal(t, wire.SearchNoMatch, res.Status, "--channel general")
	assert.Equal(t, []string{general}, freshnessConversations(res))

	// The workspace has one human member, so no --dm names two direct
	// conversations; --kind dm searches every DM, none holding the word.
	var dms int
	require.NoError(t, db.QueryRowContext(t.Context(),
		`SELECT COUNT(*) FROM conversations WHERE team_id = ? AND kind = 'dm'`, harness.TeamID).Scan(&dms))
	require.GreaterOrEqual(t, dms, 2, "the smoke workspace has the self, Slackbot, and Slack DMs")
	res = wire.SearchResult{}
	decodeDoc(t, l, &res, "search", word, "--kind", "dm")
	assert.Equal(t, wire.SearchNoMatch, res.Status, "--kind dm")
	require.Len(t, res.Freshness, 1, "--kind dm: one block for the DMs")
	assert.Equal(t, dms, res.Freshness[0].Count)
	assert.Empty(t, res.Freshness[0].Conversation)

	res = wire.SearchResult{}
	decodeDoc(t, l, &res, "search", word, "--limit", "1")
	assert.Len(t, units(res), 1, "--limit 1: the best unit")
	assert.Positive(t, res.Dropped, "the other unit counts as dropped")
	assert.True(t, res.Truncated)

	decodeDoc(t, l, &res, "search", word, "--mode", "keyword")
	assertFound(res, "--mode keyword")
	decodeDoc(t, l, &res, "search", word, "single", "--mode", "keyword")
	assert.Contains(t, hitTS(res), reply, "words are ORed: the thread holds the run word")
	decodeDoc(t, l, &res, "search", word, "single", "--all")
	assert.Contains(t, hitTS(res), single, "--all")
	for _, u := range units(res) {
		assert.NotEqual(t, wire.UnitThread, u.Kind, "--all: the thread lacks single")
	}
	semantic := l.Run("search", word, "--mode", "semantic")
	assert.Equal(t, 2, semantic.Exit, "the smoke daemon has no vector addon: usage")

	prose := l.Run("--format", "prose", "search", word)
	require.Equal(t, 0, prose.Exit, l.Redact(string(prose.Stderr)))
	assert.Contains(t, string(prose.Stdout), "smoke search reply "+word)
}

// hitTS lists the distinct messages of every unit; a thread parent can be
// in a thread unit and a run.
func hitTS(res wire.SearchResult) []string {
	var out []string
	for _, u := range units(res) {
		for _, m := range u.Messages {
			if !slices.Contains(out, m.TS) {
				out = append(out, m.TS)
			}
		}
	}
	return out
}

func isSubset(want, got []string) bool {
	return !slices.ContainsFunc(want, func(ts string) bool { return !slices.Contains(got, ts) })
}

func units(res wire.SearchResult) []wire.SearchUnit {
	var out []wire.SearchUnit
	for _, c := range res.Results {
		for _, w := range c.Weeks {
			for _, d := range w.Days {
				out = append(out, d.Units...)
			}
		}
	}
	return out
}

func freshnessConversations(res wire.SearchResult) []string {
	var out []string
	for _, f := range res.Freshness {
		out = append(out, f.Conversation)
	}
	return out
}
