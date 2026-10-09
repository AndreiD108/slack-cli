//go:build smoke

package smoke

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/test/smoke/harness"
)

// TestFiles uploads a text file and a PNG with messages send and a text file
// with messages reply in a run-id channel, then downloads each back by id and
// compares bytes. A second download to the same path is refused.
func TestFiles(t *testing.T) {
	l := harness.NewLane(t)
	waitFeedLive(t, l, l.Doc("auth", "status")["name"].(string))

	created, err := l.SlackCall(t.Context(), "conversations.create", map[string]string{"name": l.RunID.Name("files")})
	require.NoError(t, err)
	var channel struct {
		Channel struct {
			ID string `json:"id"`
		} `json:"channel"`
	}
	require.NoError(t, json.Unmarshal(created, &channel))
	id := channel.Channel.ID
	require.NotEmpty(t, id)
	l.Cleanup("archive channel "+id, func(ctx context.Context) error {
		_, err := l.SlackCall(ctx, "conversations.archive", map[string]string{"channel": id})
		return err
	})
	require.Eventually(t, func() bool { return l.Run("conversations", "get", id).Exit == 0 },
		time.Minute, time.Second, "the created channel never reached the archive from the feed")

	dir := t.TempDir()
	note := writeFixture(t, dir, "smoke-note.txt", []byte("smoke files "+l.RunID.Name("note")+"\n"))
	picture := writeFixture(t, dir, "smoke-picture.png", smokePNG(t))
	answer := writeFixture(t, dir, "smoke-answer.txt", []byte("smoke files reply\n"))

	var sent wire.MessageWritten
	mutateDoc(t, l, &sent, "messages", "send", id, "--text", "smoke files parent",
		"--file", note, "--file-title", "Smoke note", "--file", picture)
	cleanupFiles(l, sent.Files)
	require.Len(t, sent.Files, 2)
	l.Cleanup("delete parent "+sent.TS, func(ctx context.Context) error {
		_, err := l.ExecMutation(ctx, "messages", "delete", id, sent.TS)
		return err
	})

	var reply wire.MessageWritten
	mutateDoc(t, l, &reply, "messages", "reply", id, sent.TS, "--file", answer)
	cleanupFiles(l, reply.Files)
	require.Len(t, reply.Files, 1)
	assert.Equal(t, sent.TS, reply.ThreadTS)

	var msg wire.MessageReply
	decodeDoc(t, l, &msg, "messages", "get", id, sent.TS)
	assert.Equal(t, "smoke files parent", msg.Message.Text)
	require.Len(t, msg.Message.Files, 2)
	assert.Equal(t, []string{msg.Message.Files[0].ID, msg.Message.Files[1].ID}, sent.Files)

	out := t.TempDir()
	for i, path := range []string{note, picture} {
		var got wire.FileDownloaded
		decodeDoc(t, l, &got, "files", "download", sent.Files[i], "--out", out)
		assert.Equal(t, filepath.Base(path), got.Name)
		assert.Equal(t, filepath.Join(out, got.Name), got.Path, "a directory --out keeps Slack's name")
		assert.Contains(t, got.Messages, wire.FileMessage{Conversation: id, TS: sent.TS})
		assertSameBytes(t, path, got.Path)
	}
	var titled wire.FileDownloaded
	decodeDoc(t, l, &titled, "files", "download", sent.Files[0], "--out", filepath.Join(out, "renamed.txt"))
	assert.Equal(t, "Smoke note", titled.Title)
	assertSameBytes(t, note, titled.Path)

	var replied wire.FileDownloaded
	decodeDoc(t, l, &replied, "files", "download", reply.Files[0], "--out", filepath.Join(out, "reply.txt"))
	assert.Equal(t, "text/plain", replied.Mimetype)
	assertSameBytes(t, answer, replied.Path)

	again := l.Run("files", "download", reply.Files[0], "--out", replied.Path)
	assert.Equal(t, 6, again.Exit, "an existing target is a conflict: %s", l.Redact(string(again.Stderr)))
	assertSameBytes(t, answer, replied.Path)
}

func writeFixture(t *testing.T, dir, name string, body []byte) string {
	t.Helper()
	path := filepath.Join(dir, name)
	require.NoError(t, os.WriteFile(path, body, 0o600))
	return path
}

func smokePNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	for x := range 16 {
		for y := range 16 {
			img.Set(x, y, color.RGBA{R: uint8(x * 16), G: uint8(y * 16), B: 128, A: 255})
		}
	}
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, img))
	return buf.Bytes()
}

// cleanupFiles deletes uploaded files: deleting their message leaves them in
// the workspace.
func cleanupFiles(l *harness.Lane, ids []string) {
	for _, file := range ids {
		l.Cleanup("delete file "+file, func(ctx context.Context) error {
			_, err := l.SlackCall(ctx, "files.delete", map[string]string{"file": file})
			return err
		})
	}
}

func assertSameBytes(t *testing.T, want, got string) {
	t.Helper()
	wantBody, err := os.ReadFile(want)
	require.NoError(t, err)
	gotBody, err := os.ReadFile(got)
	require.NoError(t, err)
	assert.Equal(t, wantBody, gotBody, "downloaded %s differs from uploaded %s", got, want)
}
