package store

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// withTexts stores C1 messages whose text exercises the literal filter;
// 8 is a thread parent with reply 9, and 10 is deleted.
func withTexts(t *testing.T) *Store {
	t.Helper()
	s, sc := withChannel(t)
	card := json.RawMessage(`[{"kind":"card","title":"Deploy RELEASE","fields":[{"label":"env","value":"prod"}]}]`)
	link := json.RawMessage(`[{"kind":"link","url":"https://release.example.com"}]`)
	for _, m := range []Message{
		{TS: hts(1), Text: "Release notes for Q3"},
		{TS: hts(2), Text: "nothing here"},
		{TS: hts(3), Text: "Q&amp;A at 5pm"},
		{TS: hts(4), Text: "progress 100% done, a_b"},
		{TS: hts(5), Text: "progress 1000 done, axb"},
		{TS: hts(6), Attachments: card},
		{TS: hts(7), Text: "see link", Attachments: link},
		{TS: hts(8), ThreadTS: hts(8), ReplyCount: 1, Text: "parent"},
		{TS: hts(9), ThreadTS: hts(8), Text: "ÜBER release"},
		{TS: hts(10), Text: "release"},
	} {
		m.Conversation, m.User = "C1", "U1"
		upsert(t, s, sc, m)
	}
	write(t, s, sc, func(tx *TeamTx) error { _, err := tx.DeleteMessage("C1", hts(10), ""); return err })
	return s
}

func TestHistoryContainsIsLiteralAndCaseFolded(t *testing.T) {
	s := withTexts(t)
	history := func(contains string, replies bool) []string {
		t.Helper()
		rows, err := s.History(t.Context(), "T1", "C1", HistoryFilter{Contains: contains, Replies: replies, Limit: 100})
		require.NoError(t, err)
		return tsOf(rows)
	}
	assert.Equal(t, []string{hts(6), hts(1)}, history("release", false),
		"text and attachment title match; url, reply, and tombstone do not")
	assert.Equal(t, []string{hts(9), hts(6), hts(1)}, history("RELEASE", true), "replies by their own ts")
	assert.Equal(t, []string{hts(9)}, history("über", true), "non-ASCII case fold")
	assert.Equal(t, []string{hts(3)}, history("q&a", false), "Slack escapes decoded")
	assert.Equal(t, []string{hts(3)}, history("&amp;", false), "stored text as shown")
	assert.Equal(t, []string{hts(4)}, history("100%", false), "% is literal")
	assert.Equal(t, []string{hts(4)}, history("a_b", false), "_ is literal")
	assert.Equal(t, []string{hts(6)}, history("prod", false), "field value")
	assert.Equal(t, []string{hts(6)}, history("env", false), "field label")
	assert.Empty(t, history("card", false), "attachment kind is not text")

	rows, err := s.History(t.Context(), "T1", "C1", HistoryFilter{Contains: "release", Replies: true, Before: hts(9), Limit: 1})
	require.NoError(t, err)
	assert.Equal(t, []string{hts(6)}, tsOf(rows), "the page is the first match past the boundary")
}

func TestListMessagesContainsIntersects(t *testing.T) {
	s := withTexts(t)
	list := func(f MessageFilter) []string {
		t.Helper()
		f.Limit = 100
		rows, err := s.ListMessages(t.Context(), "T1", f)
		require.NoError(t, err)
		return tsOf(rows)
	}
	assert.Equal(t, []string{hts(9), hts(6), hts(1)}, list(MessageFilter{Contains: "Release"}), "replies included")
	assert.Equal(t, []string{hts(6), hts(1)}, list(MessageFilter{Contains: "release", Until: hts(8)}))
	assert.Empty(t, list(MessageFilter{Contains: "release", Users: []string{"U2"}}))
}
