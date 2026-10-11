//go:build smoke

package smoke

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/normalize"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
	"github.com/AndreiD108/slack-cli/test/smoke/harness"
)

func testDraftNativePublication(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		file, scheduled, thread bool
	}{{"text", false, false, false}, {"file-thread", true, false, true}, {"scheduled-text-thread", false, true, true}, {"scheduled-file", true, true, false}} {
		t.Run(tc.name, func(t *testing.T) {
			l := harness.NewLane(t)
			call := func(ctx context.Context, method string, params map[string]string, out any) {
				t.Helper()
				raw, err := l.SlackCall(ctx, method, params)
				require.NoError(t, err)
				require.NoError(t, json.Unmarshal(raw, out))
			}
			var channel struct {
				Channel struct {
					ID string `json:"id"`
				} `json:"channel"`
			}
			call(t.Context(), "conversations.create", map[string]string{"name": l.RunID.Name(tc.name)}, &channel)
			ch := channel.Channel.ID
			l.Cleanup("archive publication fixture", func(ctx context.Context) error { return l.ArchiveChannel(ctx, ch) })
			var parent struct {
				TS string `json:"ts"`
			}
			if tc.thread {
				call(t.Context(), "chat.postMessage", map[string]string{"channel": ch, "text": "Synthetic publication parent"}, &parent)
				l.Cleanup("delete publication parent", func(ctx context.Context) error {
					_, err := l.SlackCall(ctx, "chat.delete", map[string]string{"channel": ch, "ts": parent.TS})
					return err
				})
			}
			ids := []string{}
			if tc.file {
				const content = "Synthetic private publication attachment.\n"
				var ticket slackapi.UploadTicket
				call(t.Context(), "files.getUploadURLExternal", map[string]string{"filename": "publication.txt", "length": strconv.Itoa(len(content))}, &ticket)
				l.Cleanup("delete probe-owned file", func(ctx context.Context) error {
					_, err := l.SlackCall(ctx, "files.delete", map[string]string{"file": ticket.FileID})
					return err
				})
				var ok map[string]any
				call(t.Context(), "smoke.uploadBytes", map[string]string{"url": ticket.URL, "filename": "publication.txt", "content": content}, &ok)
				files, _ := json.Marshal([]map[string]string{{"id": ticket.FileID, "title": "Synthetic attachment"}})
				call(t.Context(), "files.completeUploadExternal", map[string]string{"files": string(files)}, &ok)
				ids = append(ids, ticket.FileID)
			}
			var bytes [16]byte
			_, err := rand.Read(bytes[:])
			require.NoError(t, err)
			bytes[6] = (bytes[6] & 15) | 64
			bytes[8] = (bytes[8] & 63) | 128
			msgID := fmt.Sprintf("%x-%x-%x-%x-%x", bytes[:4], bytes[4:6], bytes[6:8], bytes[8:10], bytes[10:])
			blocks := json.RawMessage(`[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"Synthetic publication","style":{"bold":true}},{"type":"link","url":"https://example.com/fixture","text":"Fixture"}]}]}]`)
			dest, _ := json.Marshal([]slackapi.DraftDestination{{Channel: ch, ThreadTS: parent.TS, Broadcast: tc.thread}})
			fileIDs, _ := json.Marshal(ids)
			params := map[string]string{"destinations": string(dest), "blocks": string(blocks), "file_ids": string(fileIDs), "attachments": "[]", "client_msg_id": msgID, "is_from_composer": "false"}
			var draft slackapi.DraftReply
			call(t.Context(), "drafts.create", params, &draft)
			id := draft.Draft.ID
			l.Cleanup("delete remaining publication draft", func(ctx context.Context) error {
				raw, err := l.SlackCall(ctx, "drafts.info", map[string]string{"draft_id": id})
				if err != nil {
					return err
				}
				var current slackapi.DraftReply
				if err := json.Unmarshal(raw, &current); err != nil {
					return err
				}
				if !current.Draft.Active() {
					return nil
				}
				next, err := slackapi.DraftSuccessor(current.Draft.Version)
				if err != nil {
					return err
				}
				_, err = l.SlackCall(ctx, "drafts.delete", map[string]string{"draft_id": id, "client_last_updated_ts": next})
				return err
			})
			if tc.scheduled {
				next, err := slackapi.DraftSuccessor(draft.Draft.Version)
				require.NoError(t, err)
				params["draft_id"], params["client_last_updated_ts"], params["is_from_composer"], params["date_scheduled"] = id, next, "true", strconv.FormatInt(time.Now().Add(3*time.Minute).Unix(), 10)
				call(t.Context(), "drafts.update", params, &draft)
			}
			historyMethod := "conversations.history"
			historyParams := map[string]string{"channel": ch, "limit": "100"}
			if tc.thread {
				historyMethod = "conversations.replies"
				historyParams["ts"] = parent.TS
			}
			type message struct {
				TS       string                `json:"ts"`
				ClientID string                `json:"client_msg_id"`
				ThreadTS string                `json:"thread_ts"`
				Subtype  string                `json:"subtype"`
				Blocks   json.RawMessage       `json:"blocks"`
				Files    []slackapi.FileObject `json:"files"`
			}
			l.Cleanup("delete published fixture", func(ctx context.Context) error {
				raw, err := l.SlackCall(ctx, historyMethod, historyParams)
				if err != nil {
					return err
				}
				var history struct {
					Messages []message `json:"messages"`
				}
				if err := json.Unmarshal(raw, &history); err != nil {
					return err
				}
				for _, m := range history.Messages {
					if m.ClientID == msgID {
						if _, err := l.SlackCall(ctx, "chat.delete", map[string]string{"channel": ch, "ts": m.TS}); err != nil {
							return err
						}
					}
				}
				return nil
			})
			post := map[string]string{"channel": ch, "draft_id": id, "client_msg_id": msgID, "blocks": string(blocks), "_x_app_name": "client", "_x_mode": "online", "_x_sonic": "true", "_x_reason": "webapp_message_send", "type": "message", "client_context_team_id": harness.TeamID, "include_channel_perm_error": "true"}
			method := "chat.postMessage"
			if tc.thread {
				post["thread_ts"], post["reply_broadcast"] = parent.TS, "true"
			}
			if tc.file {
				method = "files.share"
				post["files"], post["resharing_aware"], post["comment"] = ids[0], "true", normalize.FlattenBlocks(blocks)
				if tc.thread {
					post["broadcast"] = "true"
				}
			}
			var response map[string]json.RawMessage
			call(t.Context(), method, post, &response)
			t.Logf("publication response keys: %v", slices.Sorted(maps.Keys(response)))
			if messages := response["messages"]; len(messages) > 0 {
				var list []map[string]json.RawMessage
				if json.Unmarshal(messages, &list) == nil && len(list) > 0 {
					t.Logf("response message keys: %v", slices.Sorted(maps.Keys(list[0])))
				}
			}
			var terminal slackapi.DraftReply
			call(t.Context(), "drafts.info", map[string]string{"draft_id": id}, &terminal)
			var fields map[string]json.RawMessage
			require.NoError(t, json.Unmarshal(terminal.Draft.Raw, &fields))
			t.Logf("terminal draft keys: %v", slices.Sorted(maps.Keys(fields)))
			require.True(t, terminal.Draft.Sent)
			var history struct {
				Messages []message `json:"messages"`
			}
			call(t.Context(), historyMethod, historyParams, &history)
			matched := []message{}
			for _, m := range history.Messages {
				if m.ClientID == msgID {
					matched = append(matched, m)
				}
			}
			require.Len(t, matched, 1)
			assertPublicationBlocks(t, blocks, matched[0].Blocks)
			if tc.thread {
				require.Equal(t, parent.TS, matched[0].ThreadTS)
				require.Equal(t, "thread_broadcast", matched[0].Subtype)
			}
			if tc.file {
				var fileTS string
				require.NoError(t, json.Unmarshal(response["file_msg_ts"], &fileTS))
				require.Equal(t, matched[0].TS, fileTS)
				require.Len(t, matched[0].Files, 1)
				require.Equal(t, ids[0], matched[0].Files[0].ID)
			}
			t.Log("native publication preserved content, files, destination; draft consumed")
		})
	}
}
