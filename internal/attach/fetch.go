package attach

import (
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"

	"github.com/AndreiD108/slack-cli/internal/auth"
	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// Login is the login a download acts for.
type Login struct {
	Name      string
	Workspace string
	TeamID    string
	Slack     *slackapi.Client
}

var fileID = regexp.MustCompile(`^F[A-Z0-9]{4,}$`)

// Fetch downloads file id, known from the archive, to out for l.
func Fetch(ctx context.Context, st *store.Store, l Login, id, out string) (wire.FileDownloaded, error) {
	if !fileID.MatchString(id) {
		return wire.FileDownloaded{}, failure.New(failure.Usage, fmt.Sprintf("%q is not a Slack file id", id),
			"pass a file id such as F0123ABCD from the files field of `slack-cli messages get <conversation> <ts>`")
	}
	shares, err := st.FileShares(ctx, l.TeamID, id)
	if errors.Is(err, store.ErrNotFound) {
		return wire.FileDownloaded{}, failure.New(failure.NotFound, fmt.Sprintf("file %s is in no message in the local archive", id),
			"file ids are in the files field of `slack-cli messages get <conversation> <ts>` and messages history; "+
				"a file appears once sync stores its message")
	}
	if err != nil {
		return wire.FileDownloaded{}, err
	}
	f := shares[0].File
	src := shares[0].DownloadURL
	if src == "" {
		src = f.URLPrivate
	}
	if src == "" {
		return wire.FileDownloaded{}, failure.New(failure.NotFound, fmt.Sprintf("Slack gave no download URL for file %s", id),
			"the file may be external, a Slack post, or deleted; open its message with `slack-cli messages get "+
				shares[0].Conversation+" "+shares[0].TS+"`")
	}
	path, n, err := Save(ctx, l.Slack, Target{URL: src, Out: out, ID: id, Name: f.Name, Mimetype: f.Mimetype, Size: f.Size})
	if err != nil {
		return wire.FileDownloaded{}, downloadFailure(ctx, l, shares[0], err)
	}
	reply := wire.FileDownloaded{ID: id, Name: f.Name, Title: f.Title, Mimetype: f.Mimetype, Size: f.Size, Path: path, Bytes: n}
	for _, sh := range shares {
		reply.Messages = append(reply.Messages, wire.FileMessage{Conversation: sh.Conversation, TS: sh.TS})
	}
	return reply, nil
}

func downloadFailure(ctx context.Context, l Login, sh store.FileShare, err error) error {
	if f, ok := errors.AsType[*failure.Error](err); ok {
		return f
	}
	check := fmt.Sprintf("`slack-cli messages get %s %s` shows whether the message still shares it", sh.Conversation, sh.TS)
	if errors.Is(err, slackapi.ErrLoginPage) {
		// The same answer comes for a dead session and for a file this login
		// cannot open; auth.test tells them apart.
		_, probe := l.Slack.AuthTest(ctx)
		if inv, ok := errors.AsType[*slackapi.SessionInvalidError](probe); ok {
			return auth.ExpiredError(l.Name, l.Workspace, inv.Code)
		}
		return failure.New(failure.NotFound, fmt.Sprintf("Slack answered with its sign-in page instead of file %s; the login's session works", sh.File.ID),
			"the file may be deleted or private to others; "+check)
	}
	if se, ok := errors.AsType[*slackapi.SlackError](err); ok {
		return failure.New(failure.NotFound, fmt.Sprintf("Slack has no file %s for this login (%s)", sh.File.ID, se.Code),
			"the file may be deleted or private to others; "+check)
	}
	if rl, ok := errors.AsType[*slackapi.RateLimitedError](err); ok {
		wait := int(math.Ceil(rl.RetryAfter.Seconds()))
		return failure.New(failure.Remote, "Slack rate-limited the download", fmt.Sprintf("wait %d s, then rerun the command", wait)).
			WithDetails(map[string]any{"retry_after_seconds": wait})
	}
	if _, ok := errors.AsType[*slackapi.TransportError](err); ok {
		return failure.Wrap(failure.Remote, "the download from Slack failed; nothing was written",
			"rerun the command; if it repeats, check `slack-cli sync status` for the login's connection", err)
	}
	return failure.From(err)
}
