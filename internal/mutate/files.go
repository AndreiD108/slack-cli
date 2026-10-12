package mutate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/AndreiD108/slack-cli/internal/store/attempts"

	"github.com/AndreiD108/slack-cli/internal/attach"
	"github.com/AndreiD108/slack-cli/internal/config"
	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
)

// shareChecks bounds how often files.info is read for the message an
// upload was shared in; Slack completes the share after it answers.
const shareChecks = 8

// shareWait is the wait between those reads, beside the pace clock.
const shareWait = time.Second

// targetFile is a file as the attempt target records it: what the caller
// asked for, not the file's current content, so a replay does not depend on
// the source file still being there.
type targetFile struct {
	Path  string `json:"path"`
	Title string `json:"title,omitempty"`
}

func targetFiles(files []attach.File) []targetFile {
	out := make([]targetFile, len(files))
	for i, f := range files {
		out[i] = targetFile{Path: f.Path, Title: f.Title}
	}
	return out
}

// prepareFiles checks a send's files before any Slack call. A recorded
// attempt id only replays, so its files are not opened again; they come
// back unchecked, with no size.
func (m *Mutator) prepareFiles(ctx context.Context, req wire.MessageSendRequest) ([]attach.File, error) {
	if len(req.Files) == 0 {
		if len(req.FileTitles) > 0 {
			return nil, failure.New(failure.Usage, "--file-title without --file", "pass --file for each title")
		}
		return nil, nil
	}
	if len(req.Blocks) > 0 {
		return nil, failure.New(failure.Usage, "--file cannot go with --blocks: Slack shares uploaded files with text only",
			"send the files with --text, then the blocks as another message")
	}
	if req.Broadcast {
		return nil, failure.New(failure.Usage, "--file cannot go with --broadcast: Slack shares uploaded files in the thread only",
			"reply with the files, then post a link to the reply with `slack-cli messages send`")
	}
	if _, err := attempts.Get(m.Store, ctx, req.AttemptID); err == nil {
		files := make([]attach.File, len(req.Files))
		for i, p := range req.Files {
			files[i].Path = p
			if i < len(req.FileTitles) {
				files[i].Title = req.FileTitles[i]
			}
		}
		return files, nil
	}
	limit := m.UploadLimit
	if limit <= 0 {
		limit = config.DefaultUploadLimit
	}
	return attach.Prepare(req.Files, req.FileTitles, limit)
}

func uploadBytes(files []attach.File) int64 {
	var n int64
	for _, f := range files {
		n += f.Size
	}
	return n
}

// errUnchecked guards the send of files prepareFiles did not check; run
// only replays such an attempt, so it is never sent.
var errUnchecked = errors.New("files of a recorded attempt reached send unchecked")

func checked(files []attach.File) bool {
	for _, f := range files {
		if f.Size == 0 {
			return false
		}
	}
	return true
}

// sharedTS finds the ts of the message the uploaded files ids were shared
// in, from the completion reply or else from files.info. An error means it
// is unknown.
func (m *Mutator) sharedTS(ctx context.Context, c *slackapi.Client, channel string, ids []string, completed []slackapi.FileObject) (string, error) {
	for _, f := range completed {
		if sh := f.SharesIn(channel); f.ID == ids[0] && len(sh) > 0 {
			return sh[len(sh)-1].TS, nil
		}
	}
	for n := range shareChecks {
		if n > 0 {
			m.sleep(ctx, shareWait)
		}
		f, err := c.FileInfo(ctx, ids[0])
		if err != nil {
			return "", err
		}
		if sh := f.SharesIn(channel); len(sh) > 0 {
			return sh[len(sh)-1].TS, nil
		}
	}
	return "", fmt.Errorf("file %s shows no share in %s yet", ids[0], channel)
}

// hasFiles checks that a message read back shares every file id.
func hasFiles(msg slackapi.Message, ids []string) error {
	var body struct {
		Files []struct {
			ID string `json:"id"`
		} `json:"files"`
	}
	if err := json.Unmarshal(msg.Raw, &body); err != nil {
		return fmt.Errorf("decode shared message: %w", err)
	}
	var have []string
	for _, f := range body.Files {
		have = append(have, f.ID)
	}
	for _, id := range ids {
		if !slices.Contains(have, id) {
			return &mismatch{message: "the message does not share every uploaded file", observed: map[string]any{"ts": msg.TS, "files": have}}
		}
	}
	return nil
}

// allowanceFor is the extra time a send gets to upload files.
func allowanceFor(files []attach.File) time.Duration {
	if len(files) == 0 {
		return 0
	}
	return wire.UploadAllowance(uploadBytes(files))
}
