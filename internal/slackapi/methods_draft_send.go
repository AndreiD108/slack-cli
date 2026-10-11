package slackapi

import (
	"context"
	"net/url"
	"strconv"
	"strings"
)

// PublishDraft sends native content once and lets Slack consume its draft.
// Publication has no atomic version fence; callers inspect the revision first.
func (c *Client) PublishDraft(ctx context.Context, d Draft, dest DraftDestination, clientID, text string) (string, error) {
	v := url.Values{
		"channel": {dest.Channel}, "draft_id": {d.ID}, "client_msg_id": {clientID},
		"blocks": {string(d.Blocks)}, "_x_app_name": {"client"}, "_x_mode": {"online"},
		"_x_sonic": {"true"}, "_x_reason": {"webapp_message_send"}, "type": {"message"},
		"client_context_team_id": {d.TeamID}, "include_channel_perm_error": {"true"},
	}
	setIf(v, "thread_ts", dest.ThreadTS)
	for key, raw := range map[string][]byte{"attachments": d.Attachments, "unfurl": d.Unfurl, "file_permissions": d.FilePermissions} {
		if len(raw) > 0 && string(raw) != "null" {
			v.Set(key, string(raw))
		}
	}
	if len(d.FileIDs) > 0 {
		v.Set("files", strings.Join(d.FileIDs, ","))
		v.Set("resharing_aware", "true")
		v.Set("comment", text)
		v.Set("broadcast", strconv.FormatBool(dest.Broadcast))
		var out struct {
			TS string `json:"file_msg_ts"`
		}
		_, err := c.mutateInto(ctx, "files.share", v, &out)
		return out.TS, err
	}
	v.Set("text", text)
	v.Set("reply_broadcast", strconv.FormatBool(dest.Broadcast))
	var out struct {
		TS string `json:"ts"`
	}
	_, err := c.mutateInto(ctx, "chat.postMessage", v, &out)
	return out.TS, err
}
