package slackapi

import (
	"context"
	"encoding/json"
	"net/url"
	"strconv"
)

// UploadTicket is the reply to files.getUploadURLExternal: where to send the
// bytes of one file, and the id the file gets.
type UploadTicket struct {
	URL    string `json:"upload_url"`
	FileID string `json:"file_id"`
}

// UploadURL asks for an upload URL for one file of length bytes. The file is
// invisible until CompleteUpload shares it, so a retry only leaves an unused
// ticket.
func (c *Client) UploadURL(ctx context.Context, filename string, length int64) (UploadTicket, error) {
	var out UploadTicket
	_, err := c.callInto(ctx, "files.getUploadURLExternal",
		url.Values{"filename": {filename}, "length": {strconv.FormatInt(length, 10)}}, &out)
	return out, err
}

// UploadedFile is one uploaded file to share, with an optional title.
type UploadedFile struct {
	ID    string `json:"id"`
	Title string `json:"title,omitempty"`
}

// CompleteParams share uploaded files as one message in Channel, as a reply
// when ThreadTS is set; Comment becomes the message text.
type CompleteParams struct {
	Files    []UploadedFile
	Channel  string
	ThreadTS string
	Comment  string
}

// FileObject is the part of a Slack file object the CLI reads.
type FileObject struct {
	ID                 string `json:"id"`
	Name               string `json:"name"`
	Title              string `json:"title"`
	Mimetype           string `json:"mimetype"`
	Size               int64  `json:"size"`
	URLPrivate         string `json:"url_private"`
	URLPrivateDownload string `json:"url_private_download"`
	Shares             struct {
		Public  map[string][]FileShare `json:"public"`
		Private map[string][]FileShare `json:"private"`
	} `json:"shares"`
}

// FileShare is one message a file is shared in.
type FileShare struct {
	TS       string `json:"ts"`
	ThreadTS string `json:"thread_ts"`
}

// SharesIn returns the file's shares in one conversation.
func (f FileObject) SharesIn(channel string) []FileShare {
	return append(append([]FileShare(nil), f.Shares.Public[channel]...), f.Shares.Private[channel]...)
}

// CompleteUpload sends files.completeUploadExternal once. Slack may answer
// before the share exists; the returned files can lack shares.
func (c *Client) CompleteUpload(ctx context.Context, p CompleteParams) ([]FileObject, error) {
	files, err := json.Marshal(p.Files)
	if err != nil {
		return nil, err
	}
	v := url.Values{"files": {string(files)}, "channel_id": {p.Channel}}
	setIf(v, "thread_ts", p.ThreadTS)
	setIf(v, "initial_comment", p.Comment)
	var out struct {
		Files []FileObject `json:"files"`
	}
	_, err = c.mutateInto(ctx, "files.completeUploadExternal", v, &out)
	return out.Files, err
}

// CompletePrivateUpload completes uploaded files without sharing them.
func (c *Client) CompletePrivateUpload(ctx context.Context, files []UploadedFile) ([]FileObject, error) {
	raw, err := json.Marshal(files)
	if err != nil {
		return nil, err
	}
	var out struct {
		Files []FileObject `json:"files"`
	}
	_, err = c.mutateInto(ctx, "files.completeUploadExternal", url.Values{"files": {string(raw)}}, &out)
	return out.Files, err
}

// FileInfo reads one file's metadata with files.info.
func (c *Client) FileInfo(ctx context.Context, id string) (FileObject, error) {
	var out struct {
		File FileObject `json:"file"`
	}
	_, err := c.callInto(ctx, "files.info", url.Values{"file": {id}}, &out)
	return out.File, err
}
