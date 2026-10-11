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

func publicationFixture(t *testing.T, l *harness.Lane, name string) string {
	t.Helper()
	waitFeedLive(t, l, l.Doc("auth", "status")["name"].(string))
	raw, err := l.SlackCall(t.Context(), "conversations.create", map[string]string{"name": l.RunID.Name(name)})
	require.NoError(t, err)
	var out struct {
		Channel struct {
			ID string `json:"id"`
		} `json:"channel"`
	}
	require.NoError(t, json.Unmarshal(raw, &out))
	ch := out.Channel.ID
	l.Cleanup("archive publication channel", func(ctx context.Context) error { return l.ArchiveChannel(ctx, ch) })
	l.Cleanup("delete published fixture messages", func(ctx context.Context) error { return cleanupPublicationMessages(ctx, l, ch) })
	require.Eventually(t, func() bool { return l.Run("conversations", "get", ch).Exit == 0 }, time.Minute, 250*time.Millisecond)
	return ch
}

func publicationDraft(t *testing.T, l *harness.Lane, ch, thread, text string, extraFiles ...string) wire.DraftWritten {
	t.Helper()
	path := writeFixture(t, t.TempDir(), "publication.txt", []byte("Synthetic native draft attachment.\n"))
	args := []string{"drafts", "create", ch, "--text", text, "--file", path}
	for _, file := range extraFiles {
		args = append(args, "--file", file)
	}
	if thread != "" {
		args = append(args, "--thread-ts", thread, "--broadcast")
	}
	require.NoError(t, l.RequireTeam(t.Context()))
	var made wire.DraftWritten
	decodeDoc(t, l, &made, args...)
	var fileIDs []string
	for _, file := range made.Draft.Files {
		fileIDs = append(fileIDs, file.ID)
	}
	cleanupFiles(l, fileIDs)
	l.Cleanup("remove remaining native draft", func(ctx context.Context) error {
		raw, err := l.SlackCall(ctx, "drafts.info", map[string]string{"draft_id": made.Draft.ID})
		if err != nil {
			return err
		}
		var current slackapi.DraftReply
		if err = json.Unmarshal(raw, &current); err != nil {
			return err
		}
		if !current.Draft.Active() {
			return nil
		}
		next, err := slackapi.DraftSuccessor(current.Draft.Version)
		if err != nil {
			return err
		}
		_, err = l.SlackCall(ctx, "drafts.delete", map[string]string{"draft_id": made.Draft.ID, "client_last_updated_ts": next})
		return err
	})
	return made
}

func draftMutation[T any](t *testing.T, l *harness.Lane, args ...string) T {
	t.Helper()
	doc := l.Mutate(args...)
	raw, err := json.Marshal(doc)
	require.NoError(t, err)
	var out T
	require.NoError(t, json.Unmarshal(raw, &out))
	return out
}

func publicationHistory(t *testing.T, l *harness.Lane, ch, thread string) []slackapi.Message {
	t.Helper()
	method := "conversations.history"
	params := map[string]string{"channel": ch, "limit": "100"}
	if thread != "" {
		method = "conversations.replies"
		params["ts"] = thread
	}
	raw, err := l.SlackCall(t.Context(), method, params)
	require.NoError(t, err)
	var out struct {
		Messages []slackapi.Message `json:"messages"`
	}
	require.NoError(t, json.Unmarshal(raw, &out))
	return out.Messages
}

func checkDraftPublication(t *testing.T, m slackapi.Message, d wire.Draft) {
	t.Helper()
	var content struct {
		Blocks json.RawMessage       `json:"blocks"`
		Files  []slackapi.FileObject `json:"files"`
	}
	require.NoError(t, json.Unmarshal(m.Raw, &content))
	assertPublicationBlocks(t, d.Blocks, content.Blocks)
	require.Len(t, content.Files, len(d.Files))
	for i, f := range d.Files {
		assert.Equal(t, f.ID, content.Files[i].ID)
	}
	if d.ThreadTS != "" {
		assert.Equal(t, d.ThreadTS, m.ThreadTS)
	}
	if d.Broadcast {
		assert.Equal(t, "thread_broadcast", m.Subtype)
	}
}

func assertPublicationBlocks(t *testing.T, want, got json.RawMessage) {
	t.Helper()
	clean := func(raw json.RawMessage) any {
		var value any
		require.NoError(t, json.Unmarshal(raw, &value))
		var stripIDs func(any)
		stripIDs = func(v any) {
			switch node := v.(type) {
			case map[string]any:
				delete(node, "block_id")
				for _, child := range node {
					stripIDs(child)
				}
			case []any:
				for _, child := range node {
					stripIDs(child)
				}
			}
		}
		stripIDs(value)
		return value
	}
	assert.Equal(t, clean(want), clean(got))
}

func testDraftPublication(t *testing.T) {
	for _, scheduled := range []bool{false, true} {
		t.Run(fmt.Sprintf("scheduled-%t", scheduled), func(t *testing.T) {
			l := harness.NewLane(t)
			ch := publicationFixture(t, l, fmt.Sprintf("publish-%t", scheduled))
			parent := l.Mutate("messages", "send", ch, "--text", "Synthetic publication parent")["ts"].(string)
			made := publicationDraft(t, l, ch, parent, "*Synthetic* <https://example.test/publication|link>")
			at := time.Now().Add(2 * time.Minute).Truncate(time.Second)
			if scheduled {
				made = draftMutation[wire.DraftWritten](t, l, "drafts", "schedule", made.Draft.ID, "--version", made.Draft.Version, "--at", at.Format(time.RFC3339))
			}
			args := []string{"drafts", "send", made.Draft.ID, "--version", made.Draft.Version, "--attempt-id", l.RunID.Name(fmt.Sprintf("send-%t", scheduled))}
			assert.Equal(t, 4, l.Run(args...).Exit)
			sent := draftMutation[wire.DraftSent](t, l, args...)
			assert.Equal(t, "sent", sent.State)
			assert.False(t, sent.CleanupPending)
			require.NoError(t, l.RestartDaemon(t.Context()))
			again := draftMutation[wire.DraftSent](t, l, args...)
			assert.Equal(t, sent, again)
			if scheduled {
				waitDraftInstant(t, at.Add(15*time.Second))
			}
			matches := 0
			for _, m := range publicationHistory(t, l, ch, parent) {
				if m.TS != parent {
					matches++
					assert.Equal(t, sent.TS, m.TS)
					checkDraftPublication(t, m, made.Draft)
				}
			}
			assert.Equal(t, 1, matches, "replay and the old schedule must not duplicate publication")
			raw, err := l.SlackCall(t.Context(), "drafts.info", map[string]string{"draft_id": made.Draft.ID})
			require.NoError(t, err)
			var terminal slackapi.DraftReply
			require.NoError(t, json.Unmarshal(raw, &terminal))
			assert.True(t, terminal.Draft.Sent)
		})
	}
}

func cleanupPublicationMessages(ctx context.Context, l *harness.Lane, ch string) error {
	read := func(method string, params map[string]string) ([]slackapi.Message, error) {
		raw, err := l.SlackCall(ctx, method, params)
		if err != nil {
			return nil, err
		}
		var page struct {
			Messages []slackapi.Message `json:"messages"`
			HasMore  bool               `json:"has_more"`
		}
		if err = json.Unmarshal(raw, &page); err != nil {
			return nil, err
		}
		if page.HasMore {
			return nil, fmt.Errorf("unexpected pagination in isolated publication fixture")
		}
		return page.Messages, nil
	}
	messages, err := read("conversations.history", map[string]string{"channel": ch, "limit": "100"})
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	var ids []string
	for _, m := range messages {
		if m.ReplyCount > 0 {
			replies, err := read("conversations.replies", map[string]string{"channel": ch, "ts": m.TS, "limit": "100"})
			if err != nil {
				return err
			}
			for _, reply := range replies {
				if reply.TS != m.TS && !seen[reply.TS] {
					seen[reply.TS] = true
					ids = append(ids, reply.TS)
				}
			}
		}
	}
	for _, m := range messages {
		if !seen[m.TS] {
			seen[m.TS] = true
			ids = append(ids, m.TS)
		}
	}
	for _, ts := range ids {
		if _, err = l.SlackCall(ctx, "chat.delete", map[string]string{"channel": ch, "ts": ts}); err != nil {
			return err
		}
	}
	return nil
}

func waitDraftInstant(t *testing.T, at time.Time) {
	t.Helper()
	timer := time.NewTimer(time.Until(at))
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-t.Context().Done():
		t.Fatal(t.Context().Err())
	}
}
