// Package attach moves file bodies between the local disk and Slack: the
// three-step external upload that shares files into a message, and the
// download of a stored file reference to a path. Bodies never enter the
// archive.
package attach

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/AndreiD108/slack-cli/internal/config"
	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
)

// File is one local file to upload.
type File struct {
	Path  string `json:"path"`
	Size  int64  `json:"size"`
	Title string `json:"title,omitempty"`
}

// Name is the file name Slack shows.
func (f File) Name() string { return filepath.Base(f.Path) }

// Prepare checks the files of an upload before any Slack call: absolute
// paths to readable regular files, not empty, at most limit bytes each.
// titles[i] titles paths[i].
func Prepare(paths, titles []string, limit int64) ([]File, error) {
	if len(titles) > len(paths) {
		return nil, failure.New(failure.Usage, fmt.Sprintf("%d --file-title values for %d --file values", len(titles), len(paths)),
			"pass at most one --file-title per --file; the n-th title goes to the n-th file")
	}
	files := make([]File, len(paths))
	for i, p := range paths {
		if !filepath.IsAbs(p) {
			return nil, failure.New(failure.Usage, fmt.Sprintf("file path %q is not absolute", p),
				"the CLI and daemon builds may differ; rerun with the installed slack-cli")
		}
		st, err := os.Stat(p)
		if err != nil {
			return nil, failure.New(failure.Usage, fmt.Sprintf("cannot read --file %s: %v", p, pathError(err)), "pass a readable file")
		}
		switch {
		case !st.Mode().IsRegular():
			return nil, failure.New(failure.Usage, fmt.Sprintf("--file %s is not a regular file", p), "pass a file, not a directory or device")
		case st.Size() == 0:
			return nil, failure.New(failure.Usage, fmt.Sprintf("--file %s is empty", p), "Slack does not take empty files; pass a file with content")
		case st.Size() > limit:
			return nil, failure.New(failure.Usage, fmt.Sprintf("--file %s is %d bytes, over the %d MB cap per file", p, st.Size(), limit>>20),
				fmt.Sprintf("send a smaller file, or set %s higher in the daemon's environment and restart the daemon", config.EnvUploadLimit))
		}
		files[i] = File{Path: p, Size: st.Size()}
		if i < len(titles) {
			files[i].Title = titles[i]
		}
	}
	return files, nil
}

// pathError drops the path os errors repeat.
func pathError(err error) error {
	if pe, ok := errors.AsType[*os.PathError](err); ok {
		return pe.Err
	}
	return err
}

// Destination is where an upload is shared: a conversation, a thread when
// ThreadTS is set, with Comment as the message text.
type Destination struct {
	Channel  string
	ThreadTS string
	Comment  string
}

// Share uploads files and shares them as one message in dest. ids are the
// uploaded file ids in files order, set once every upload is done, also
// when completion fails; completed is Slack's completion reply. Any failure
// before the final files.completeUploadExternal leaves nothing visible in
// Slack; only that last call can be ambiguous.
func Share(ctx context.Context, c *slackapi.Client, files []File, dest Destination) (ids []string, completed []slackapi.FileObject, err error) {
	uploaded := make([]slackapi.UploadedFile, len(files))
	ids = make([]string, len(files))
	for i, f := range files {
		id, err := upload(ctx, c, f, nil)
		if err != nil {
			return nil, nil, err
		}
		uploaded[i] = slackapi.UploadedFile{ID: id, Title: f.Title}
		ids[i] = id
	}
	completed, err = c.CompleteUpload(ctx, slackapi.CompleteParams{
		Files: uploaded, Channel: dest.Channel, ThreadTS: dest.ThreadTS, Comment: dest.Comment,
	})
	return ids, completed, err
}

func upload(ctx context.Context, c *slackapi.Client, f File, allocated func(string) error) (string, error) {
	r, err := os.Open(f.Path)
	if err != nil {
		return "", failure.New(failure.Usage, fmt.Sprintf("cannot read --file %s: %v", f.Path, pathError(err)), "pass a readable file")
	}
	defer func() { _ = r.Close() }()
	st, err := r.Stat()
	if err != nil || st.Size() != f.Size {
		return "", failure.New(failure.Conflict, fmt.Sprintf("--file %s changed while the write ran", f.Path),
			"rerun the command once the file stops changing")
	}
	ticket, err := c.UploadURL(ctx, f.Name(), f.Size)
	if err != nil {
		return "", err
	}
	if allocated != nil {
		if err := allocated(ticket.FileID); err != nil {
			return "", err
		}
	}
	if err := c.UploadBytes(ctx, ticket.URL, f.Name(), r, f.Size); err != nil {
		return "", err
	}
	return ticket.FileID, nil
}
