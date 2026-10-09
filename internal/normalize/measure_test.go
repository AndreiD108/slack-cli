//go:build measure

package normalize

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	_ "modernc.org/sqlite" // registers the "sqlite" driver
)

// TestMeasureTextKeepsReferences reads a sample of the live archive copy at
// ~/tmp/slack-cli-measure while it still holds raw and blocks (schema 9) and
// checks, per message, that the mentions and links found in the folded text
// equal the ones the pre-024 renderer found in text and blocks together. It
// also times normalize.Message over the sample, the backfill's cost per row.
func TestMeasureTextKeepsReferences(t *testing.T) {
	path := filepath.Join(os.Getenv("HOME"), "tmp", "slack-cli-measure", "slack.db")
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=query_only(1)")
	require.NoError(t, err)
	defer db.Close()
	ctx := context.Background()
	var version int
	require.NoError(t, db.QueryRowContext(ctx, "SELECT MAX(version) FROM schema_migrations").Scan(&version))
	require.Less(t, version, 11, "the copy was migrated already; re-copy the archive (see notes.md)")
	rows, err := db.QueryContext(ctx, `SELECT text, COALESCE(blocks, ''), raw FROM messages
		WHERE deleted = 0 AND (blocks IS NOT NULL OR raw LIKE '%"attachments"%' OR rowid % 7 = 0) LIMIT 200000`)
	require.NoError(t, err)
	defer rows.Close()
	var n, withBlocks, folded, botNamed, withAttachments int
	var decode time.Duration
	for rows.Next() {
		var text, blocks, raw string
		require.NoError(t, rows.Scan(&text, &blocks, &raw))
		n++
		if blocks != "" {
			withBlocks++
		}
		before := collector{seen: map[string]bool{}}
		before.mrkdwn(text)
		before.blocks(json.RawMessage(blocks))
		after := Text(text, json.RawMessage(blocks))
		mentions, links := References(after)
		if !assert.Equal(t, before.mentions, mentions, "mentions of %q", text) || !assert.Equal(t, before.links, links, "links of %q", text) {
			t.FailNow()
		}
		if after != text && text != "" {
			folded++
		}
		start := time.Now()
		c := Message(json.RawMessage(raw))
		decode += time.Since(start)
		if c.BotName != "" {
			botNamed++
		}
		if len(c.Attachments) > 0 {
			withAttachments++
		}
	}
	require.NoError(t, rows.Err())
	fmt.Printf("sample %d messages: %d with blocks, %d texts gained block-only references, %d bot names, %d with attachments\n",
		n, withBlocks, folded, botNamed, withAttachments)
	fmt.Printf("normalize.Message: %s per row\n", (decode / time.Duration(max(n, 1))).Round(time.Microsecond))
}
