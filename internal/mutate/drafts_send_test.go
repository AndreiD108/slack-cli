package mutate

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/AndreiD108/slack-cli/internal/store/attempts"
	"github.com/AndreiD108/slack-cli/internal/store/userstate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/fakeslack"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
)

func TestDraftSendNativeContentAndReplay(t *testing.T) {
	for _, files := range []bool{false, true} {
		for _, scheduled := range []bool{false, true} {
			t.Run(map[bool]string{false: "text", true: "files"}[files]+map[bool]string{false: "-ordinary", true: "-scheduled"}[scheduled], func(t *testing.T) {
				f := newFixture(t)
				parent := f.seed("C1", self, "parent", "", true)
				req := wire.DraftCreateRequest{AttemptID: "create-send", Conversation: "C1", ThreadTS: parent, Broadcast: true, DraftContent: draftText("*Bold* <@U0PEER> <https://example.test|link>")}
				if files {
					path := filepath.Join(t.TempDir(), "file.txt")
					require.NoError(t, os.WriteFile(path, []byte("synthetic attachment"), 0o600))
					req.Files = []string{path}
				}
				made := decode[wire.DraftWritten](t)(f.m.CreateDraft(t.Context(), f.login, req))
				if scheduled {
					made = decode[wire.DraftWritten](t)(f.m.ScheduleDraft(t.Context(), f.login, wire.DraftScheduleRequest{DraftTarget: wire.DraftTarget{AttemptID: "schedule-send", ID: made.Draft.ID, Version: made.Draft.Version}, At: time.Now().Add(time.Hour).Unix()}))
				}
				target := wire.DraftTarget{AttemptID: "send-once", ID: made.Draft.ID, Version: made.Draft.Version}
				sent := decode[wire.DraftSent](t)(f.m.SendDraft(t.Context(), f.login, target))
				assert.Equal(t, "sent", sent.State)
				assert.False(t, sent.CleanupPending)
				msg, ok := f.message("C1", sent.TS)
				require.True(t, ok)
				assert.Equal(t, parent, msg.ThreadTS)
				assert.Contains(t, msg.Text, "<@U0PEER>")
				terminal, err := userstate.GetDraft(f.st, t.Context(), team, self, made.Draft.ID)
				require.NoError(t, err)
				assert.True(t, terminal.Sent)
				method := "chat.postMessage"
				if files {
					method = "files.share"
				}
				posts := f.srv.RequestsFor(method)
				require.Len(t, posts, 1)
				assert.Equal(t, made.Draft.ID, posts[0].Form.Get("draft_id"))
				assert.False(t, posts[0].Form.Has("current_draft_last_updated_ts"))
				var snapshot struct {
					Draft    slackapi.Draft `json:"draft"`
					ClientID string         `json:"publication_client_msg_id"`
				}
				require.NoError(t, json.Unmarshal(f.attempt(target.AttemptID).Snapshot, &snapshot))
				assert.Equal(t, made.Draft.Version, snapshot.Draft.Version)
				assert.Equal(t, posts[0].Form.Get("client_msg_id"), snapshot.ClientID)
				assert.NotEqual(t, snapshot.Draft.ClientMsgID, snapshot.ClientID)
				before := len(f.srv.Requests())
				again := decode[wire.DraftSent](t)(f.m.SendDraft(t.Context(), f.login, target))
				assert.Equal(t, sent, again)
				assert.Len(t, f.srv.Requests(), before)
				assert.Empty(t, f.srv.RequestsFor("drafts.delete"))
				target.Version = "1700000000.000001"
				_, err = f.m.SendDraft(t.Context(), f.login, target)
				assert.Equal(t, failure.Usage, failed(t, err).Class)
			})
		}
	}
}

func TestDraftSendFailuresNeverRepublish(t *testing.T) {
	for _, mode := range []string{"stale", "rejected", "ambiguous", "unread-message", "unread-draft", "unconsumed-draft"} {
		t.Run(mode, func(t *testing.T) {
			f := newFixture(t)
			d := f.humanDraft("C1")
			target := wire.DraftTarget{AttemptID: "send-failure", ID: d.ID, Version: d.Version}
			switch mode {
			case "stale":
				d.Version = ""
				f.ws.PutDraft(d)
			case "rejected":
				f.srv.Inject("chat.postMessage", fakeslack.SlackError("not_in_channel"))
			case "ambiguous":
				f.srv.Inject("chat.postMessage", fakeslack.Reset())
			case "unread-message":
				f.srv.Inject("conversations.history", fakeslack.Reset())
			case "unread-draft":
				f.srv.Inject("drafts.info", fakeslack.Before(func() {}), fakeslack.Reset())
			case "unconsumed-draft":
				f.srv.Inject("drafts.info", fakeslack.Before(func() {}), fakeslack.Before(func() { d.Version = ""; f.ws.PutDraft(d) }))
			}
			reply, err := f.m.SendDraft(t.Context(), f.login, target)
			if mode == "unread-draft" || mode == "unconsumed-draft" {
				sent := decode[wire.DraftSent](t)(reply, err)
				assert.True(t, sent.CleanupPending)
				_, ok := f.message("C1", sent.TS)
				assert.True(t, ok, "confirmed message must still apply")
				assert.Equal(t, attempts.AttemptConfirmed, f.attempt(target.AttemptID).State)
			} else {
				require.Error(t, err)
				state := attempts.AttemptUncertain
				if mode == "stale" || mode == "rejected" {
					state = attempts.AttemptFailed
				}
				assert.Equal(t, state, f.attempt(target.AttemptID).State)
			}
			before := len(f.srv.Requests())
			_, replayErr := f.m.SendDraft(t.Context(), f.login, target)
			assert.Equal(t, err == nil, replayErr == nil)
			assert.Len(t, f.srv.Requests(), before)
			assert.Empty(t, f.srv.RequestsFor("drafts.delete"))
		})
	}
}

func TestDraftSendOpensNativeRecipientDestination(t *testing.T) {
	f := newFixture(t)
	d := f.humanDraft("C1")
	d.FromComposer = true
	d.Destinations = json.RawMessage(`[{"user_ids":["U0THIRD"]}]`)
	d.Version = ""
	d = f.ws.PutDraft(d)
	sent := decode[wire.DraftSent](t)(f.m.SendDraft(t.Context(), f.login, wire.DraftTarget{AttemptID: "send-unopened", ID: d.ID, Version: d.Version}))
	assert.NotEmpty(t, sent.Conversation)
	assert.Equal(t, "U0THIRD", f.conversation(sent.Conversation).DMUserID)
	_, ok := f.message(sent.Conversation, sent.TS)
	assert.True(t, ok)
	assert.Len(t, f.srv.RequestsFor("drafts.info"), 3)
}
