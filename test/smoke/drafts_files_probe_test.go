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
	"time"

	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/slackapi"
	"github.com/AndreiD108/slack-cli/test/smoke/harness"
)

func testDraftPrivateFiles(t *testing.T) {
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
	call("conversations.create", map[string]string{"name": l.RunID.Name("draft-file-probe")}, &channel)
	l.Cleanup("archive file probe channel", func(ctx context.Context) error { return l.ArchiveChannel(ctx, channel.Channel.ID) })
	var parent struct {
		TS string `json:"ts"`
	}
	call("chat.postMessage", map[string]string{"channel": channel.Channel.ID, "text": "Synthetic draft thread parent"}, &parent)
	l.Cleanup("delete probe parent", func(ctx context.Context) error {
		_, err := l.SlackCall(ctx, "chat.delete", map[string]string{"channel": channel.Channel.ID, "ts": parent.TS})
		return err
	})
	const content = "Synthetic private draft attachment.\n"
	var ticket slackapi.UploadTicket
	call("files.getUploadURLExternal", map[string]string{"filename": "draft-fixture.txt", "length": strconv.Itoa(len(content))}, &ticket)
	l.Cleanup("delete probe-owned file", func(ctx context.Context) error {
		_, err := l.SlackCall(ctx, "files.delete", map[string]string{"file": ticket.FileID})
		return err
	})
	var ok map[string]any
	call("smoke.uploadBytes", map[string]string{"url": ticket.URL, "filename": "draft-fixture.txt", "content": content}, &ok)
	completed, _ := json.Marshal([]map[string]string{{"id": ticket.FileID, "title": "Synthetic draft attachment"}})
	call("files.completeUploadExternal", map[string]string{"files": string(completed)}, &ok)
	assertPrivate := func() {
		t.Helper()
		var info struct {
			File slackapi.FileObject `json:"file"`
		}
		call("files.info", map[string]string{"file": ticket.FileID}, &info)
		require.Empty(t, info.File.Shares.Public)
		require.Empty(t, info.File.Shares.Private)
		require.Equal(t, int64(len(content)), info.File.Size)
	}
	assertPrivate()
	t.Log("completed file remains unshared")
	var bytes [16]byte
	_, err := rand.Read(bytes[:])
	require.NoError(t, err)
	bytes[6] = (bytes[6] & 15) | 64
	bytes[8] = (bytes[8] & 63) | 128
	msgID := fmt.Sprintf("%x-%x-%x-%x-%x", bytes[:4], bytes[4:6], bytes[6:8], bytes[8:10], bytes[10:])
	destinations, _ := json.Marshal([]map[string]any{{"channel_id": channel.Channel.ID, "thread_ts": parent.TS, "broadcast": true}})
	fileIDs, _ := json.Marshal([]string{ticket.FileID})
	params := map[string]string{
		"destinations": string(destinations), "client_msg_id": msgID, "is_from_composer": "false", "attachments": "[]", "file_ids": string(fileIDs),
		"blocks": `[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"Synthetic formatted draft","style":{"bold":true}},{"type":"link","url":"https://example.com/draft","text":"Fixture"}]}]}]`,
	}
	type draft struct {
		ID           string          `json:"id"`
		Version      string          `json:"last_updated_ts"`
		Files        []string        `json:"file_ids"`
		Deleted      bool            `json:"is_deleted"`
		Scheduled    int64           `json:"date_scheduled"`
		Blocks       json.RawMessage `json:"blocks"`
		Destinations json.RawMessage `json:"destinations"`
	}
	var created struct {
		Draft draft `json:"draft"`
	}
	call("drafts.create", params, &created)
	next := func(s string) string {
		pieces := strings.SplitN(s, ".", 2)
		require.Len(t, pieces, 2)
		require.Len(t, pieces[1], 6)
		n, err := strconv.ParseInt(pieces[0]+pieces[1], 10, 64)
		require.NoError(t, err)
		n++
		return fmt.Sprintf("%d.%06d", n/1000000, n%1000000)
	}
	l.Cleanup("delete file probe draft", func(ctx context.Context) error {
		raw, err := l.SlackCall(ctx, "drafts.info", map[string]string{"draft_id": created.Draft.ID})
		if err != nil {
			return err
		}
		var state struct {
			Draft draft `json:"draft"`
		}
		if err := json.Unmarshal(raw, &state); err != nil {
			return err
		}
		if state.Draft.Deleted {
			return nil
		}
		_, err = l.SlackCall(ctx, "drafts.delete", map[string]string{"draft_id": state.Draft.ID, "client_last_updated_ts": next(state.Draft.Version)})
		return err
	})
	require.Equal(t, []string{ticket.FileID}, created.Draft.Files)
	assertPrivate()
	t.Log("private file attached to ordinary draft without a share")
	params["draft_id"] = created.Draft.ID
	params["client_last_updated_ts"] = next(created.Draft.Version)
	params["date_scheduled"] = strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10)
	params["is_from_composer"] = "true"
	var scheduled struct {
		Draft draft `json:"draft"`
	}
	call("drafts.update", params, &scheduled)
	require.Positive(t, scheduled.Draft.Scheduled)
	require.Equal(t, created.Draft.Files, scheduled.Draft.Files)
	require.JSONEq(t, string(created.Draft.Blocks), string(scheduled.Draft.Blocks))
	require.JSONEq(t, string(created.Draft.Destinations), string(scheduled.Draft.Destinations))
	assertPrivate()
	t.Log("native schedule retains private file, formatting, and destination without sharing")
}
