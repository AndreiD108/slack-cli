package wire

import "time"

// PathFileDownload fetches one file's body to a path: GET ?id=&out=, out an
// absolute path to a file or an existing directory.
const PathFileDownload = "/v1/files/download"

// UploadRate is the slowest transfer, in bytes per second, a write with
// files is given time for; UploadAllowance applies it.
const UploadRate = 256 << 10

// UploadAllowance is the time added to a write's bound for uploading
// totalBytes; the CLI and the daemon both apply it.
func UploadAllowance(totalBytes int64) time.Duration {
	return time.Duration(totalBytes/UploadRate+1) * time.Second
}

// FileMessage is one message a file is shared in.
type FileMessage struct {
	Conversation string `json:"conversation"`
	TS           string `json:"ts"`
}

// FileDownloaded is the reply to files download: the file's metadata and
// where its body was written. Bytes is what was written; Size is Slack's.
type FileDownloaded struct {
	ID       string        `json:"id"`
	Name     string        `json:"name"`
	Title    string        `json:"title,omitempty"`
	Mimetype string        `json:"mimetype"`
	Size     int64         `json:"size"`
	Path     string        `json:"path"`
	Bytes    int64         `json:"bytes"`
	Messages []FileMessage `json:"messages"`
}
