//go:build smoke

package smoke

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/test/smoke/harness"
)

// testOrganization runs the organization commands in a run-id channel: a
// message saved with a due time, completed, and removed; a text reminder set,
// completed, and deleted; the channel and a thread marked read, then unread;
// a section created, filled with the channel, moved, emptied, and deleted.
// Each write is read back at once from the local archive.
func testOrganization(t *testing.T) {
	l := harness.NewLane(t)
	login := l.Doc("auth", "status")["name"].(string)
	waitFeedLive(t, l, login)

	created, err := l.SlackCall(t.Context(), "conversations.create", map[string]string{"name": l.RunID.Name("org")})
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
	require.Eventually(t, func() bool { return l.Run("conversations", "get", id).Exit == 0 },
		time.Minute, time.Second, "the created channel never reached the archive from the feed")

	var first, second, reply wire.MessageWritten
	mutateDoc(t, l, &first, "messages", "send", id, "--text", "smoke org first")
	mutateDoc(t, l, &second, "messages", "send", id, "--text", "smoke org second")
	mutateDoc(t, l, &reply, "messages", "reply", id, first.TS, "--text", "smoke org reply")

	savedLane(t, l, id, first.TS)
	remindersLane(t, l)
	readLane(t, l, id, first.TS, second.TS, reply.TS)
	sectionsLane(t, l, id)
}

func savedLane(t *testing.T, l *harness.Lane, id, ts string) {
	due := time.Now().Add(24 * time.Hour).Unix()
	var item wire.SavedWritten
	savedRemoved := false
	l.Cleanup("unsave "+ts, func(ctx context.Context) error {
		if savedRemoved {
			return nil
		}
		return tolerateNotFound(l.ExecMutation(ctx, "saved", "remove", id, ts))
	})
	mutateDoc(t, l, &item, "saved", "add", id, ts, "--due", strconv.FormatInt(due, 10))
	assert.Equal(t, time.Unix(due, 0).UTC().Format(time.RFC3339), item.Item.DueAt)
	assert.Equal(t, wire.SavedOpen, item.Item.State)
	var list wire.SavedList
	decodeDoc(t, l, &list, "saved", "list", "--conversation", id)
	require.Len(t, list.Items, 1, "readable at once")
	assert.Equal(t, ts, list.Items[0].TS)

	mutateDoc(t, l, &item, "saved", "complete", id, ts)
	assert.Equal(t, wire.SavedCompleted, item.Item.State)
	decodeDoc(t, l, &list, "saved", "list", "--conversation", id, "--state", "completed")
	require.Len(t, list.Items, 1)

	var removed wire.SavedRemoved
	mutateDoc(t, l, &removed, "saved", "remove", id, ts)
	savedRemoved = true
	decodeDoc(t, l, &list, "saved", "list", "--conversation", id)
	assert.Empty(t, list.Items)
}

func remindersLane(t *testing.T, l *harness.Lane) {
	text := "smoke " + l.RunID.Name("reminder")
	at := time.Now().Add(48 * time.Hour).UTC().Truncate(time.Minute)
	var item wire.SavedWritten
	mutateDoc(t, l, &item, "reminders", "add", "--text", text, "--at", at.Format(time.RFC3339))
	rid := item.Item.ID
	require.NotEmpty(t, rid)
	reminderDeleted := false
	l.Cleanup("delete reminder "+rid, func(ctx context.Context) error {
		if reminderDeleted {
			return nil
		}
		return tolerateNotFound(l.ExecMutation(ctx, "reminders", "delete", rid))
	})
	assert.Equal(t, "reminder", item.Item.Type)
	assert.Equal(t, text, item.Item.Text)
	assert.Equal(t, at.UTC().Format(time.RFC3339), item.Item.DueAt)
	var list wire.SavedList
	decodeDoc(t, l, &list, "reminders", "list", "--state", "open")
	assert.True(t, slices.ContainsFunc(list.Items, func(it wire.SavedItem) bool { return it.ID == rid }), "listed at once")

	mutateDoc(t, l, &item, "reminders", "complete", rid)
	assert.Equal(t, wire.SavedCompleted, item.Item.State)
	var removed wire.SavedRemoved
	mutateDoc(t, l, &removed, "reminders", "delete", rid)
	reminderDeleted = true
	decodeDoc(t, l, &list, "reminders", "list")
	assert.False(t, slices.ContainsFunc(list.Items, func(it wire.SavedItem) bool { return it.ID == rid }))
}

func readLane(t *testing.T, l *harness.Lane, id, first, second, reply string) {
	var marked wire.ReadMarked
	mutateDoc(t, l, &marked, "read", "mark", id)
	assert.Equal(t, second, marked.LastRead, "default: the newest stored message")
	var conv wire.ConversationReply
	decodeDoc(t, l, &conv, "conversations", "get", id)
	assert.Equal(t, second, conv.LastRead)

	mutateDoc(t, l, &marked, "read", "unmark", id, "--ts", second)
	assert.Less(t, marked.LastRead, second)
	assert.GreaterOrEqual(t, marked.LastRead, first)
	decodeDoc(t, l, &conv, "conversations", "get", id)
	assert.Equal(t, marked.LastRead, conv.LastRead)

	mutateDoc(t, l, &marked, "read", "mark-thread", id, first)
	assert.Equal(t, reply, marked.LastRead)
	var thread wire.MessageList
	decodeDoc(t, l, &thread, "threads", "replies", id, first)
	assert.Equal(t, reply, thread.LastRead)
	mutateDoc(t, l, &marked, "read", "unmark-thread", id, first, "--ts", reply)
	assert.Less(t, marked.LastRead, reply)
	decodeDoc(t, l, &thread, "threads", "replies", id, first)
	assert.Equal(t, marked.LastRead, thread.LastRead)
}

func sectionsLane(t *testing.T, l *harness.Lane, id string) {
	var list wire.SectionList
	builtIn := -1
	require.Eventually(t, func() bool {
		list = wire.SectionList{}
		decodeDoc(t, l, &list, "sections", "list")
		builtIn = slices.IndexFunc(list.Items, func(s wire.Section) bool { return s.Type != "standard" })
		return builtIn >= 0
	}, 5*time.Minute, time.Second, "Slack's built-in sections never reached the archive")
	after := list.Items[builtIn].ID

	var sec wire.SectionWritten
	mutateDoc(t, l, &sec, "sections", "create", l.RunID.Name("section"))
	sid := sec.Section.ID
	require.NotEmpty(t, sid)
	sectionDeleted := false
	l.Cleanup("delete section "+sid, func(ctx context.Context) error {
		if sectionDeleted {
			return nil
		}
		return tolerateNotFound(l.ExecMutation(ctx, "sections", "delete", sid))
	})
	assert.Equal(t, "standard", sec.Section.Type)

	mutateDoc(t, l, &sec, "sections", "rename", sid, l.RunID.Name("renamed"))
	assert.Equal(t, l.RunID.Name("renamed"), sec.Section.Name)
	mutateDoc(t, l, &sec, "sections", "add", sid, id)
	assert.Equal(t, []string{id}, sec.Section.Conversations)
	mutateDoc(t, l, &sec, "sections", "move", sid, "--after", after)
	decodeDoc(t, l, &list, "sections", "list")
	at := slices.IndexFunc(list.Items, func(s wire.Section) bool { return s.ID == after })
	require.GreaterOrEqual(t, at, 0)
	require.Less(t, at+1, len(list.Items))
	assert.Equal(t, sid, list.Items[at+1].ID, "moved right after "+after)
	assert.Equal(t, []string{id}, list.Items[at+1].Conversations)

	mutateDoc(t, l, &sec, "sections", "remove", sid, id)
	assert.Empty(t, sec.Section.Conversations)
	var deleted wire.SectionDeleted
	mutateDoc(t, l, &deleted, "sections", "delete", sid)
	sectionDeleted = true
	decodeDoc(t, l, &list, "sections", "list")
	assert.False(t, slices.ContainsFunc(list.Items, func(s wire.Section) bool { return s.ID == sid }))
}

// tolerateNotFound treats a cleanup whose target is already gone as done.
func tolerateNotFound(res harness.Result, err error) error {
	if err != nil && res.Exit == exitNotFound {
		return nil
	}
	return err
}

// exitNotFound is the CLI's exit code of class not_found.
const exitNotFound = 5
