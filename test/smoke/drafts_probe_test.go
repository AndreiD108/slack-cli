//go:build smoke

package smoke

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"maps"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/AndreiD108/slack-cli/internal/normalize"
	"github.com/AndreiD108/slack-cli/test/smoke/harness"
)

func testDraftProtocol(t *testing.T) {
	l := harness.NewLane(t)
	call := func(method string, params map[string]string) map[string]json.RawMessage {
		t.Helper()
		raw, err := l.SlackCall(t.Context(), method, params)
		if err != nil {
			t.Fatal(err)
		}
		var out map[string]json.RawMessage
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	str := func(raw json.RawMessage) string {
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	channel := call("conversations.create", map[string]string{"name": l.RunID.Name("draft-probe")})
	var ch struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(channel["channel"], &ch); err != nil {
		t.Fatal(err)
	}
	l.Cleanup("archive probe channel", func(ctx context.Context) error { return l.ArchiveChannel(ctx, ch.ID) })
	dest, _ := json.Marshal([]map[string]string{{"channel_id": ch.ID}})
	blocks := func(text string) string {
		b, _ := json.Marshal([]any{map[string]any{"type": "rich_text", "elements": []any{map[string]any{"type": "rich_text_section", "elements": []any{map[string]string{"type": "text", "text": text}}}}}})
		return string(b)
	}
	var idBytes [16]byte
	if _, err := rand.Read(idBytes[:]); err != nil {
		t.Fatal(err)
	}
	idBytes[6] = (idBytes[6] & 15) | 64
	idBytes[8] = (idBytes[8] & 63) | 128
	msgID := fmt.Sprintf("%x-%x-%x-%x-%x", idBytes[:4], idBytes[4:6], idBytes[6:8], idBytes[8:10], idBytes[10:])
	createParams := map[string]string{"destinations": string(dest), "blocks": blocks("Synthetic draft A"), "client_msg_id": msgID, "is_from_composer": "false", "attachments": "[]", "file_ids": "[]"}
	created := call("drafts.create", createParams)
	var draft map[string]json.RawMessage
	if err := json.Unmarshal(created["draft"], &draft); err != nil {
		t.Fatal(err)
	}
	id := str(draft["id"])
	read := func(ctx context.Context) (map[string]json.RawMessage, error) {
		raw, err := l.SlackCall(ctx, "drafts.info", map[string]string{"draft_id": id})
		if err != nil {
			return nil, err
		}
		var info struct {
			Draft map[string]json.RawMessage `json:"draft"`
		}
		err = json.Unmarshal(raw, &info)
		return info.Draft, err
	}
	version := func(d map[string]json.RawMessage) string { return str(d["last_updated_ts"]) }
	successor := func(s string) string {
		parts := strings.SplitN(s, ".", 2)
		if len(parts) != 2 || len(parts[1]) != 6 {
			t.Fatal("unexpected timestamp shape")
		}
		n, err := strconv.ParseInt(parts[0]+parts[1], 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		n++
		return fmt.Sprintf("%d.%06d", n/1000000, n%1000000)
	}
	l.Cleanup("delete probe draft", func(ctx context.Context) error {
		d, err := read(ctx)
		if err != nil {
			return err
		}
		if string(d["is_deleted"]) == "true" {
			return nil
		}
		_, err = l.SlackCall(ctx, "drafts.delete", map[string]string{"draft_id": id, "client_last_updated_ts": successor(version(d))})
		return err
	})
	update := func(v, text string) map[string]string {
		return map[string]string{"draft_id": id, "client_last_updated_ts": v, "destinations": string(dest), "blocks": blocks(text), "client_msg_id": msgID, "attachments": "[]", "file_ids": "[]", "is_from_composer": "false"}
	}
	check := func(want string) map[string]json.RawMessage {
		t.Helper()
		d, err := read(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		got := normalize.FlattenBlocks(d["blocks"])
		t.Logf("read-back text matches=%t; deleted=%s", got == want, d["is_deleted"])
		if got != want {
			t.Fatalf("synthetic draft content: got %q, want %q", got, want)
		}
		return d
	}
	old := version(draft)
	_, err := l.SlackCall(t.Context(), "drafts.update", update(old, "Exact current version"))
	t.Logf("exact current version result=%v", err)
	check("Synthetic draft A")
	_, err = l.SlackCall(t.Context(), "drafts.update", update(successor(old), "Synthetic draft B"))
	t.Logf("current one-tick successor result=%v", err)
	if err != nil {
		t.Fatal("current same-precision successor refused; no usable version fence")
	}
	current := check("Synthetic draft B")
	if version(current) == old {
		t.Fatal("version did not advance")
	}
	_, err = l.SlackCall(t.Context(), "drafts.update", update(successor(old), "Must not replace B"))
	t.Logf("stale one-tick successor update=%v", err)
	if err == nil {
		t.Error("stale successor update accepted")
	}
	check("Synthetic draft B")
	_, err = l.SlackCall(t.Context(), "drafts.delete", map[string]string{"draft_id": id, "client_last_updated_ts": successor(old)})
	t.Logf("stale one-tick successor delete=%v", err)
	if err == nil {
		t.Error("stale successor delete accepted")
	}
	after := check("Synthetic draft B")
	if string(after["is_deleted"]) != "false" || version(after) != version(current) {
		t.Fatal("stale successor write changed draft")
	}
	occupied := maps.Clone(createParams)
	idBytes[15] ^= 1
	occupied["client_msg_id"] = fmt.Sprintf("%x-%x-%x-%x-%x", idBytes[:4], idBytes[4:6], idBytes[6:8], idBytes[8:10], idBytes[10:])
	raw, occupiedErr := l.SlackCall(t.Context(), "drafts.create", occupied)
	t.Logf("occupied composer create=%v", occupiedErr)
	if occupiedErr == nil {
		var extra struct {
			Draft map[string]json.RawMessage `json:"draft"`
		}
		if err := json.Unmarshal(raw, &extra); err != nil {
			t.Fatal(err)
		}
		extraID := str(extra.Draft["id"])
		t.Logf("second create returned original id=%t; composer=%s", extraID == id, extra.Draft["is_from_composer"])
		if extraID != id {
			_, cleanupErr := l.SlackCall(t.Context(), "drafts.delete", map[string]string{"draft_id": extraID, "client_last_updated_ts": successor(version(extra.Draft))})
			if cleanupErr != nil {
				t.Fatal(cleanupErr)
			}
		}
		check("Synthetic draft B")
		t.Fatal("occupied composer accepted another create")
	}
	check("Synthetic draft B")
	scheduled := update(successor(version(current)), "Synthetic scheduled draft")
	scheduled["date_scheduled"] = fmt.Sprint(time.Now().Add(time.Hour).Unix())
	scheduled["is_from_composer"] = "true"
	call("drafts.update", scheduled)
	scheduledState := check("Synthetic scheduled draft")
	if string(scheduledState["date_scheduled"]) == "0" {
		t.Fatal("schedule not stored")
	}
	_, err = l.SlackCall(t.Context(), "drafts.update", update(successor(version(current)), "Must not alter scheduled draft"))
	t.Logf("stale ordinary edit after schedule=%v", err)
	if err == nil {
		t.Error("stale ordinary edit accepted after schedule")
	}
	check("Synthetic scheduled draft")
	_, err = l.SlackCall(t.Context(), "drafts.delete", map[string]string{"draft_id": id, "client_last_updated_ts": successor(version(current))})
	t.Logf("stale ordinary delete after schedule=%v", err)
	if err == nil {
		t.Error("stale ordinary delete accepted after schedule")
	}
	afterSchedule := check("Synthetic scheduled draft")
	if version(afterSchedule) != version(scheduledState) || string(afterSchedule["date_scheduled"]) != string(scheduledState["date_scheduled"]) || string(afterSchedule["is_deleted"]) != "false" {
		t.Fatal("stale ordinary write altered scheduled draft")
	}
	current = scheduledState
	_, err = l.SlackCall(t.Context(), "drafts.delete", map[string]string{"draft_id": id, "client_last_updated_ts": successor(version(current))})
	t.Logf("current one-tick successor delete=%v", err)
	if err != nil {
		t.Fatal(err)
	}
	deleted, err := read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if string(deleted["is_deleted"]) != "true" {
		t.Fatal("delete not confirmed")
	}
}
