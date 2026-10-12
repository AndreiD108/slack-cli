package mutate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"

	"github.com/AndreiD108/slack-cli/internal/store/attempts"

	"github.com/AndreiD108/slack-cli/internal/auth"
	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
)

// notFoundCodes are Slack errors that mean the target does not exist or is
// out of the login's reach.
var notFoundCodes = map[string]string{
	"channel_not_found": "check the conversation with `slack-cli conversations get <id>`; it may be private to others or deleted",
	"not_in_channel":    "join the conversation first with `slack-cli conversations join <conversation>`, or ask a member to invite you",
	"message_not_found": "check the ts with `slack-cli messages get <conversation> <ts>`",
	"thread_not_found":  "check the thread parent's ts with `slack-cli messages get <conversation> <ts>`",
	"user_not_found":    "check the member with `slack-cli members resolve <member>`",
	"users_not_found":   "check each member with `slack-cli members resolve <member>`",
	"saved_not_found":   "list the login's Later items with `slack-cli saved list` or `slack-cli reminders list`",
	"section_not_found": "list the login's sections with `slack-cli sections list`",
	"draft_not_found":   "list the login's active drafts with `slack-cli drafts list`",
}

// unsupportedCodes are Slack errors meaning the method is not available to
// a browser session on this workspace.
var unsupportedCodes = map[string]bool{
	"unknown_method": true, "method_deprecated": true, "not_allowed_token_type": true, "missing_scope": true,
}

// usageCodes are Slack errors about the request's content.
var usageCodes = map[string]string{
	"no_text":               "pass --text, or --blocks with at least one block",
	"msg_too_long":          "shorten the text; Slack caps a message at 40,000 characters",
	"invalid_blocks":        "fix the blocks JSON; Slack's Block Kit reference lists each block's fields",
	"invalid_blocks_format": "--blocks must be a JSON array of block objects",
	"invalid_name":          "pass an emoji name without colons that exists in this workspace",
	"invalid_arguments":     "check the command's arguments with --help",
	"time_in_past":          "schedule again with --at at least two minutes ahead to allow transit time",
	"time_too_far":          "schedule again with --at no more than 120 days ahead",
	"too_many_reactions":    "remove a reaction before adding another",
	"too_many_users":        "a group DM holds at most 8 members besides you",
}

// slackFailure maps a write that did not apply: Slack refused it, it was
// rate limited, or it never left the daemon.
func slackFailure(err error, l Login, op string) *failure.Error {
	if inv, ok := errors.AsType[*slackapi.SessionInvalidError](err); ok {
		return auth.ExpiredError(l.Name, l.Workspace, inv.Code)
	}
	if errors.Is(err, slackapi.ErrSessionReplaced) {
		next := "rerun the command with a consent code for the current session"
		if op == wire.OpDraftCreate || op == wire.OpDraftEdit || op == wire.OpDraftDelete {
			next = "read the draft again, then use a fresh attempt id for the current session"
		}
		return failure.New(failure.Conflict, fmt.Sprintf("login %q got a new session after this request was authorized; %s was not sent", l.Name, op), next)
	}
	if se, ok := errors.AsType[*slackapi.SlackError](err); ok {
		details := map[string]any{"slack_error": se.Code}
		if unsupportedCodes[se.Code] {
			details["unsupported"], details["slack_method"] = true, se.Method
			return failure.New(failure.Remote, fmt.Sprintf("%s is unsupported: Slack refused %s for this login's session (%s)", op, se.Method, se.Code),
				"nothing was changed; do this in the Slack client instead").WithDetails(details)
		}
		switch se.Code {
		case "draft_has_conflict", "attached_draft_exists", "draft_update_invalid", "draft_delete_invalid", "draft_already_sent", "draft_already_deleted":
			return failure.New(failure.Conflict, "Slack refused "+op+": "+se.Code, "read `slack-cli drafts list` and inspect the current draft before starting another attempt").WithDetails(details)
		}
		if next, ok := notFoundCodes[se.Code]; ok {
			return failure.New(failure.NotFound, fmt.Sprintf("Slack refused %s: %s", op, se.Code), next).WithDetails(details)
		}
		if next, ok := usageCodes[se.Code]; ok {
			return failure.New(failure.Usage, fmt.Sprintf("Slack refused %s: %s", op, se.Code), next).WithDetails(details)
		}
		return failure.New(failure.Remote, fmt.Sprintf("Slack refused %s: %s", op, se.Code),
			"Slack does not allow this change for this login; do not retry it unchanged").WithDetails(details)
	}
	if rl, ok := errors.AsType[*slackapi.RateLimitedError](err); ok {
		wait := int(math.Ceil(rl.RetryAfter.Seconds()))
		return failure.New(failure.Remote, fmt.Sprintf("Slack rate-limited %s; nothing was applied", op),
			fmt.Sprintf("wait %d s, then rerun the command", wait)).WithDetails(map[string]any{"retry_after_seconds": wait})
	}
	if _, ok := errors.AsType[*slackapi.TransportError](err); ok || errors.Is(err, context.DeadlineExceeded) {
		return failure.Wrap(failure.Remote, fmt.Sprintf("could not reach Slack for %s; nothing was sent", op),
			"rerun the command; if it repeats, check `slack-cli sync status` for the login's connection", err)
	}
	return failure.From(err)
}

// withAttempt returns f with the attempt id and state added to its details.
func withAttempt(f *failure.Error, id string, state attempts.AttemptState) *failure.Error {
	d := map[string]any{wire.DetailAttemptID: id, wire.DetailAttemptState: string(state)}
	maps.Copy(d, f.Details)
	return f.WithDetails(d)
}

// uncertain is the failure for a write Slack may or may not have applied.
func uncertain(id, message, verify string) *failure.Error {
	return withAttempt(failure.New(failure.Remote, message,
		"do not resend blindly: "+verify+"; resend only after that shows the change is missing"), id, attempts.AttemptUncertain)
}

// checkFailure maps a postcondition that contradicted the write or could
// not run.
func checkFailure(err error, l Login, id string, op operation) *failure.Error {
	if mm, ok := errors.AsType[*mismatch](err); ok {
		f := failure.New(failure.Conflict, fmt.Sprintf("Slack accepted %s but its state contradicts it: %s", op.name, mm.message),
			"read the observed state in details and decide; another client may have changed it at the same time")
		return withAttempt(f.WithDetails(map[string]any{"observed": mm.observed}), id, attempts.AttemptFailed)
	}
	if _, ok := errors.AsType[*slackapi.SessionInvalidError](err); ok {
		return withAttempt(failure.New(failure.Auth,
			fmt.Sprintf("Slack accepted %s, then rejected the login's session before the result could be checked", op.name),
			auth.LoginStep(l.Workspace)), id, attempts.AttemptUncertain)
	}
	return uncertain(id, fmt.Sprintf("Slack accepted %s but reading it back failed, so the result is unchecked", op.name), op.verify)
}

// storedFailure rebuilds the failure a failed attempt returned.
func storedFailure(a attempts.Attempt) error {
	var b wire.ErrorBody
	if err := json.Unmarshal(a.Outcome, &b); err != nil || b.Message == "" || b.NextStep == "" {
		return withAttempt(failure.New(failure.Remote, fmt.Sprintf("attempt %s of %s failed", a.ID, a.Operation),
			"`slack-cli attempts get "+a.ID+"` shows what is recorded"), a.ID, a.State)
	}
	return failure.New(b.Class, b.Message, b.NextStep).WithDetails(b.Details)
}
