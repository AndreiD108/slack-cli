package normalize

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDraftBlocksFormattingAndReferences(t *testing.T) {
	raw, err := DraftBlocks("*bold _nested_* `literal <@U1>` &amp; <@U2> <#C1|general> <!here> :wave: <https://example.test?a=1&amp;b=2|link>")
	require.NoError(t, err)
	assert.JSONEq(t, `[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[
 {"type":"text","text":"bold ","style":{"bold":true}},
 {"type":"text","text":"nested","style":{"bold":true,"italic":true}},
 {"type":"text","text":" "},
 {"type":"text","text":"literal <@U1>","style":{"code":true}},
 {"type":"text","text":" & "},{"type":"user","user_id":"U2"},
 {"type":"text","text":" "},{"type":"channel","channel_id":"C1"},
 {"type":"text","text":" "},{"type":"broadcast","range":"here"},
 {"type":"text","text":" "},{"type":"emoji","name":"wave"},
 {"type":"text","text":" "},{"type":"link","url":"https://example.test?a=1&b=2","text":"link"}
 ]}]}]`, string(raw))
}

func TestDraftBlocksListsQuotesAndCode(t *testing.T) {
	raw, err := DraftBlocks("> quoted\n> second\n3. three\n4. four\n  - nested\n```a < b &amp; c```end")
	require.NoError(t, err)
	assert.JSONEq(t, `[{"type":"rich_text","elements":[
 {"type":"rich_text_quote","elements":[{"type":"text","text":"quoted\nsecond"}]},
 {"type":"rich_text_list","style":"ordered","offset":2,"indent":0,"elements":[
 {"type":"rich_text_section","elements":[{"type":"text","text":"three"}]},
 {"type":"rich_text_section","elements":[{"type":"text","text":"four"}]}]},
 {"type":"rich_text_list","style":"bullet","indent":1,"elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"nested"}]}]},
 {"type":"rich_text_preformatted","elements":[{"type":"text","text":"a < b & c"}]},
 {"type":"rich_text_section","elements":[{"type":"text","text":"end"}]}]}]`, string(raw))
}

func TestDraftBlocksLiteralMarkersAndEmptyContent(t *testing.T) {
	for _, text := range []string{"file_name_here", "*unclosed", "こんにちは_世界_", "a < b", ""} {
		raw, err := DraftBlocks(text)
		require.NoError(t, err)
		assert.Equal(t, text, FlattenBlocks(raw))
	}
}
