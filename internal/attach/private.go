package attach

import (
	"context"
	"slices"

	"github.com/AndreiD108/slack-cli/internal/store/attempts"

	"github.com/AndreiD108/slack-cli/internal/failure"

	"github.com/AndreiD108/slack-cli/internal/slackapi"
)

// Private uploads and completes files without a channel or message. Record must
// durably retain each ID before bytes leave and each confirmed stage afterward.
// A failure never deletes files, including files whose completion is uncertain.
func Private(ctx context.Context, c *slackapi.Client, files []File, record func(attempts.AttemptUpload) error) ([]string, []slackapi.FileObject, error) {
	ids := make([]string, 0, len(files))
	uploaded := make([]slackapi.UploadedFile, 0, len(files))
	for _, f := range files {
		id, err := upload(ctx, c, f, func(id string) error {
			return record(attempts.AttemptUpload{ID: id, Title: f.Title, Stage: attempts.UploadAllocated})
		})
		if err != nil {
			return ids, nil, err
		}
		ids = append(ids, id)
		uploaded = append(uploaded, slackapi.UploadedFile{ID: id, Title: f.Title})
		if err := record(attempts.AttemptUpload{ID: id, Title: f.Title, Stage: attempts.UploadBytesSent}); err != nil {
			return ids, nil, err
		}
	}
	if len(uploaded) == 0 {
		return ids, nil, nil
	}
	completed, err := c.CompletePrivateUpload(ctx, uploaded)
	if err != nil {
		return ids, nil, err
	}
	missing := false
	for _, f := range uploaded {
		if !slices.ContainsFunc(completed, func(got slackapi.FileObject) bool { return got.ID == f.ID }) {
			missing = true
			continue
		}
		if err := record(attempts.AttemptUpload{ID: f.ID, Title: f.Title, Stage: attempts.UploadCompleted}); err != nil {
			return ids, completed, err
		}
	}
	if missing {
		return ids, completed, failure.New(failure.Remote, "Slack did not confirm every private upload", "inspect the attempt and its private file IDs in Slack before any new attempt")
	}
	return ids, completed, nil
}
