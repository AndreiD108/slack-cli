//go:build smoke

package smoke

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/test/smoke/harness"
)

func testDraftPagination(t *testing.T) {
	l := harness.NewLane(t)
	call := func(method string, params map[string]string, out any) {
		t.Helper()
		raw, err := l.SlackCall(t.Context(), method, params)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(raw, out))
	}
	var channel struct {
		Channel struct {
			ID string `json:"id"`
		} `json:"channel"`
	}
	call("conversations.create", map[string]string{"name": l.RunID.Name("draft-pages-probe")}, &channel)
	l.Cleanup("archive pagination probe channel", func(ctx context.Context) error { return l.ArchiveChannel(ctx, channel.Channel.ID) })
	type draft struct {
		ID      string `json:"id"`
		Version string `json:"last_updated_ts"`
		Deleted bool   `json:"is_deleted"`
	}
	next := func(s string) string {
		pieces := strings.SplitN(s, ".", 2)
		require.Len(t, pieces, 2)
		require.Len(t, pieces[1], 6)
		n, err := strconv.ParseInt(pieces[0]+pieces[1], 10, 64)
		require.NoError(t, err)
		n++
		return fmt.Sprintf("%d.%06d", n/1000000, n%1000000)
	}
	owned := map[string]bool{}
	for i := range 3 {
		var b [16]byte
		_, err := rand.Read(b[:])
		require.NoError(t, err)
		b[6] = (b[6] & 15) | 64
		b[8] = (b[8] & 63) | 128
		uuid := fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
		destinations, _ := json.Marshal([]map[string]string{{"channel_id": channel.Channel.ID}})
		blocks, _ := json.Marshal([]any{map[string]any{"type": "rich_text", "elements": []any{map[string]any{"type": "rich_text_section", "elements": []any{map[string]string{"type": "text", "text": fmt.Sprintf("Synthetic pagination draft %d", i)}}}}}})
		var out struct {
			Draft draft `json:"draft"`
		}
		call("drafts.create", map[string]string{"client_msg_id": uuid, "destinations": string(destinations), "blocks": string(blocks), "file_ids": "[]", "attachments": "[]", "is_from_composer": "true"}, &out)
		id := out.Draft.ID
		owned[id] = true
		l.Cleanup("delete pagination probe draft", func(ctx context.Context) error {
			raw, err := l.SlackCall(ctx, "drafts.info", map[string]string{"draft_id": id})
			if err != nil {
				return err
			}
			var d struct {
				Draft draft `json:"draft"`
			}
			if err := json.Unmarshal(raw, &d); err != nil {
				return err
			}
			if d.Draft.Deleted {
				return nil
			}
			_, err = l.SlackCall(ctx, "drafts.delete", map[string]string{"draft_id": id, "client_last_updated_ts": next(d.Draft.Version)})
			return err
		})
	}
	for _, boundary := range []string{"next_ts"} {
		params := map[string]string{"is_active": "true", "limit": "1"}
		seen := map[string]bool{}
		complete := false
		for page := range 100 {
			var raw map[string]json.RawMessage
			call("drafts.list", params, &raw)
			var rows []draft
			require.NoError(t, json.Unmarshal(raw["drafts"], &rows))
			var more bool
			require.NoError(t, json.Unmarshal(raw["has_more"], &more))
			t.Logf("boundary=%s page=%d count=%d has_more=%t", boundary, page, len(rows), more)
			for key := range raw {
				if key != "ok" && key != "drafts" && key != "files" && key != "has_more" {
					t.Logf("reply field=%s", key)
				}
			}
			repeated := false
			for _, d := range rows {
				if seen[d.ID] {
					repeated = true
				}
				seen[d.ID] = true
			}
			if repeated {
				t.Logf("boundary=%s repeated draft", boundary)
				break
			}
			if !more {
				complete = true
				break
			}
			require.NotEmpty(t, rows, "incomplete listing without a boundary")
			params[boundary] = rows[len(rows)-1].Version
		}
		require.True(t, complete, "draft listing did not complete")
		count := 0
		for id := range owned {
			if seen[id] {
				count++
			}
		}
		t.Logf("boundary=%s reached owned=%d/3", boundary, count)
		require.Equal(t, 3, count)
	}
	params := map[string]string{"limit": "1"}
	seen := map[string]bool{}
	complete := false
	for range 100 {
		var active struct {
			IDs  []string `json:"active_draft_ids"`
			More bool     `json:"has_more"`
			Next string   `json:"next_ts"`
		}
		call("drafts.listActive", params, &active)
		t.Logf("active id count=%d has_more=%t next_present=%t", len(active.IDs), active.More, active.Next != "")
		for _, id := range active.IDs {
			require.False(t, seen[id])
			seen[id] = true
		}
		if !active.More {
			complete = true
			break
		}
		require.NotEmpty(t, active.Next)
		require.NotEqual(t, params["next_ts"], active.Next)
		params["next_ts"] = active.Next
	}
	require.True(t, complete, "active draft listing did not complete")
	for id := range owned {
		require.True(t, seen[id])
	}
}
