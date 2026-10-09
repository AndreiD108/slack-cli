package normalize

import (
	"encoding/json"
	"strings"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

// slackAttachment is the part of a Slack attachment the summary reads.
type slackAttachment struct {
	Title       string `json:"title"`
	TitleLink   string `json:"title_link"`
	Pretext     string `json:"pretext"`
	Text        string `json:"text"`
	Fallback    string `json:"fallback"`
	Footer      string `json:"footer"`
	ServiceName string `json:"service_name"`
	OriginalURL string `json:"original_url"`
	FromURL     string `json:"from_url"`
	AuthorName  string `json:"author_name"`
	ChannelID   string `json:"channel_id"`
	// TS is a string on a quoted message and a number on some cards
	// (Grafana); only the quote's is content.
	TS          json.RawMessage `json:"ts"`
	IsMsgUnfurl bool            `json:"is_msg_unfurl"`
	IsAppUnfurl bool            `json:"is_app_unfurl"`
	AppID       string          `json:"app_id"`
	AppURL      string          `json:"app_unfurl_url"`
	Fields      []struct {
		Title string `json:"title"`
		Value string `json:"value"`
	} `json:"fields"`
	Blocks json.RawMessage `json:"blocks"`
}

// Attachments summarizes Slack's raw attachments array as wire records, in
// order; one that ends with no title, text, fields, or url is left out. The
// index and the store's attachments column use the same summary.
func Attachments(raw json.RawMessage) []wire.Attachment {
	var in []json.RawMessage
	if len(raw) == 0 || json.Unmarshal(raw, &in) != nil {
		return nil
	}
	var out []wire.Attachment
	for _, one := range in {
		// A field of an unexpected type leaves the others decoded.
		var a slackAttachment
		_ = json.Unmarshal(one, &a)
		if rec, ok := attachment(a); ok {
			out = append(out, rec)
		}
	}
	return out
}

// attachment builds the summary of one attachment; ok false when nothing
// of it is content.
func attachment(a slackAttachment) (wire.Attachment, bool) {
	rec := wire.Attachment{Title: strings.TrimSpace(a.Title)}
	switch {
	case a.IsMsgUnfurl:
		rec.Kind, rec.URL = wire.AttachmentQuote, a.FromURL
		rec.Author, rec.Conversation = a.AuthorName, a.ChannelID
		_ = json.Unmarshal(a.TS, &rec.TS)
	case a.IsAppUnfurl || a.AppID != "":
		rec.Kind, rec.URL, rec.Service = wire.AttachmentApp, firstOf(a.AppURL, a.TitleLink), a.ServiceName
	case a.ServiceName != "" || a.OriginalURL != "":
		// Some unfurls (Wikipedia) name the site in author_name instead.
		rec.Kind, rec.URL, rec.Service = wire.AttachmentLink, firstOf(a.OriginalURL, a.TitleLink), firstOf(a.ServiceName, a.AuthorName)
	default:
		rec.Kind, rec.URL = wire.AttachmentCard, a.TitleLink
	}
	rec.Text = attachmentText(a)
	if rec.Kind == wire.AttachmentQuote {
		rec.Text = strings.TrimSpace(strings.TrimSuffix(rec.Text, "<"+a.FromURL+"|View original message>"))
	}
	for _, f := range a.Fields {
		if v := strings.TrimSpace(f.Value); v != "" {
			rec.Fields = append(rec.Fields, wire.AttachmentField{Label: strings.TrimSpace(f.Title), Value: v})
		}
	}
	if footer := strings.TrimSpace(a.Footer); footer != "" && footer != rec.Title && footer != rec.Service && footer != rec.Text {
		rec.Footer = footer
	}
	return rec, rec.Title != "" || rec.Text != "" || len(rec.Fields) > 0 || rec.URL != ""
}

// attachmentText is pretext and text joined when both exist, else whichever
// exists, else the flattened attachment blocks, else the fallback.
func attachmentText(a slackAttachment) string {
	if text := joinNonEmpty([]string{a.Pretext, a.Text}, "\n"); text != "" {
		return text
	}
	if text := FlattenBlocks(a.Blocks); text != "" {
		return text
	}
	return strings.TrimSpace(a.Fallback)
}
