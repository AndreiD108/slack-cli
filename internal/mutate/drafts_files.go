package mutate

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"maps"

	"github.com/AndreiD108/slack-cli/internal/store/attempts"

	"github.com/AndreiD108/slack-cli/internal/attach"
	"github.com/AndreiD108/slack-cli/internal/config"
	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
	"github.com/AndreiD108/slack-cli/internal/store"
)

func draftUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 15) | 64
	b[8] = (b[8] & 63) | 128
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func (m *Mutator) prepareDraftFiles(ctx context.Context, id string, content wire.DraftContent) ([]attach.File, error) {
	if len(content.FileTitles) > len(content.Files) {
		return nil, failure.New(failure.Usage, "a file title has no corresponding file", "pass at most one --file-title per --file")
	}
	_, err := attempts.Get(m.Store, ctx, id)
	if err == nil {
		files := make([]attach.File, len(content.Files))
		for i, path := range content.Files {
			files[i].Path = path
			if i < len(content.FileTitles) {
				files[i].Title = content.FileTitles[i]
			}
		}
		return files, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	limit := m.UploadLimit
	if limit <= 0 {
		limit = config.DefaultUploadLimit
	}
	return attach.Prepare(content.Files, content.FileTitles, limit)
}

func (m *Mutator) uploadDraftFiles(ctx context.Context, l Login, id string, files []attach.File) ([]string, []slackapi.FileObject, error) {
	if !checked(files) {
		return nil, nil, errUnchecked
	}
	return attach.Private(ctx, l.Slack, files, func(file attempts.AttemptUpload) error {
		if file.ID == "" {
			return failure.New(failure.Remote, "Slack did not return an upload file ID", "inspect `slack-cli attempts get "+id+"` before starting another attempt")
		}
		record, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordBudget)
		defer cancel()
		if err := m.Store.Write(record, func(tx *store.Tx) error { return attempts.RecordAttemptUpload(tx, id, file) }); err != nil {
			return failure.Wrap(failure.Internal, "could not record private upload progress", "run `slack-cli attempts get "+id+"` and inspect the private files in Slack before any new attempt", err)
		}
		return nil
	})
}

func (m *Mutator) withUploadProgress(ctx context.Context, id string, f *failure.Error) *failure.Error {
	record, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordBudget)
	defer cancel()
	a, err := attempts.Get(m.Store, record, id)
	if err != nil || len(a.Uploads) == 0 {
		return f
	}
	details := maps.Clone(f.Details)
	if details == nil {
		details = map[string]any{}
	}
	details["uploads"] = a.Uploads
	return failure.New(f.Class, f.Message, f.NextStep+"; private uploads were retained: inspect `slack-cli attempts get "+id+"` and those files in Slack before any new attempt").WithDetails(details)
}
