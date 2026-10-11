//go:build smoke

package smoke

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
	"github.com/AndreiD108/slack-cli/test/smoke/harness"
)

func testDrafts(t *testing.T) {
	l := harness.NewLane(t)
	waitFeedLive(t, l, l.Doc("auth", "status")["name"].(string))
	raw, err := l.SlackCall(t.Context(), "conversations.create", map[string]string{"name": l.RunID.Name("drafts")})
	require.NoError(t, err)
	var channel struct {
		Channel struct {
			ID string `json:"id"`
		} `json:"channel"`
	}
	require.NoError(t, json.Unmarshal(raw, &channel))
	conv := channel.Channel.ID
	l.Cleanup("archive draft fixture channel", func(ctx context.Context) error { return l.ArchiveChannel(ctx, conv) })
	require.Eventually(t, func() bool { return l.Run("conversations", "get", conv).Exit == 0 }, time.Minute, 250*time.Millisecond)
	path := writeFixture(t, t.TempDir(), "draft.txt", []byte("Synthetic unpublished draft attachment.\n"))
	text := "*Synthetic draft* <https://example.test/draft|fixture>"
	var made wire.DraftWritten
	require.NoError(t, l.RequireTeam(t.Context()))
	decodeDoc(t, l, &made, "drafts", "create", conv, "--text", text, "--file", path)
	require.NotEmpty(t, made.Draft.ID)
	ids := make([]string, 0, len(made.Draft.Files))
	for _, file := range made.Draft.Files {
		ids = append(ids, file.ID)
	}
	cleanupFiles(l, ids)
	deleted := false
	l.Cleanup("delete ordinary fixture draft", func(ctx context.Context) error {
		if deleted {
			return nil
		}
		raw, err := l.SlackCall(ctx, "drafts.info", map[string]string{"draft_id": made.Draft.ID})
		if err != nil {
			return err
		}
		var info slackapi.DraftReply
		if err := json.Unmarshal(raw, &info); err != nil {
			return err
		}
		if !info.Draft.Active() {
			return nil
		}
		if err := l.RequireTeam(ctx); err != nil {
			return err
		}
		r, err := l.Exec(ctx, "drafts", "delete", made.Draft.ID, "--version", info.Draft.Version)
		if err != nil {
			return err
		}
		if r.Exit != 0 {
			return fmt.Errorf("draft cleanup: %s", l.Redact(string(r.Stderr)))
		}
		return nil
	})
	require.Len(t, made.Draft.Files, 1)
	require.Equal(t, "ordinary", made.Draft.State)
	require.True(t, made.Draft.Attached)
	var local wire.DraftReply
	decodeDoc(t, l, &local, "drafts", "get", made.Draft.ID)
	assert.Equal(t, made.Draft, local.Draft)

	checkNative := func(id string) slackapi.DraftReply {
		raw, err := l.SlackCall(t.Context(), "drafts.info", map[string]string{"draft_id": id})
		require.NoError(t, err)
		var info slackapi.DraftReply
		require.NoError(t, json.Unmarshal(raw, &info))
		return info
	}
	native := checkNative(made.Draft.ID)
	assert.Equal(t, []string{made.Draft.Files[0].ID}, native.Draft.FileIDs)
	fileRaw, err := l.SlackCall(t.Context(), "files.info", map[string]string{"file": made.Draft.Files[0].ID})
	require.NoError(t, err)
	var file struct {
		File slackapi.FileObject `json:"file"`
	}
	require.NoError(t, json.Unmarshal(fileRaw, &file))
	assert.Empty(t, file.File.Shares.Public)
	assert.Empty(t, file.File.Shares.Private)
	require.NoError(t, l.RequireTeam(t.Context()))
	assert.Equal(t, 6, l.Run("drafts", "create", conv, "--text", "must not replace").Exit)
	var edited wire.DraftWritten
	require.NoError(t, l.RequireTeam(t.Context()))
	decodeDoc(t, l, &edited, "drafts", "edit", made.Draft.ID, "--version", made.Draft.Version, "--text", "Synthetic replacement")
	assert.Equal(t, made.Draft.Files, edited.Draft.Files)
	require.NoError(t, l.RequireTeam(t.Context()))
	assert.Equal(t, 6, l.Run("drafts", "delete", made.Draft.ID, "--version", made.Draft.Version).Exit)
	after := checkNative(made.Draft.ID)
	assert.False(t, after.Draft.Deleted)
	assert.Equal(t, edited.Draft.Version, after.Draft.Version)
	var removed wire.DraftDeleted
	require.NoError(t, l.RequireTeam(t.Context()))
	decodeDoc(t, l, &removed, "drafts", "delete", edited.Draft.ID, "--version", edited.Draft.Version)
	deleted = true
	assert.True(t, checkNative(made.Draft.ID).Draft.Deleted)
	assert.Equal(t, 5, l.Run("drafts", "get", made.Draft.ID).Exit)
}
