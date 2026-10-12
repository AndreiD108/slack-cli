# mutate

Remote writes for every login: each write is reserved as an attempt before Slack is contacted, sent once, read
back from Slack, recorded, and applied to the local store through `internal/apply`. See `../../CLAUDE.md` for the
consent and Slack HTTP contracts.

## Scope

Everything under `internal/mutate/`. No nested CLAUDE.md.

## File tree

Use this tree as a map — scan it to find the parts your task touches, then go straight there.

<!-- BEGIN FILE TREE -->
```
conversations.go     Open (DM/group DM, self-DM), SetMember (join/leave; private invisible once left)
conversations_test.go open DM/self-DM/group DM (stored by im_open/mpim_open), join/leave/private leave, unreflected join
drafts.go            version-bound ordinary and consented scheduled draft writes, private files, checked local application
drafts_checks.go     expected revision, scheduled/terminal refusal, occupied composer, native-content read-back
drafts_files.go      private upload stages on attempts, replay without disk reads, retained-upload error details
drafts_send.go       pinned native publication, text/files read-back, consumed draft observation and cleanup_pending
drafts_send_test.go  ordinary/scheduled file publication, replay, failed checks, stale versions and unopened DM
drafts_snapshot.go   persist the inspected native draft before a remote change
drafts_schedule.go   version-bound native schedule/reschedule, time bounds, acceptance read-back
drafts_schedule_test.go schedule acceptance/replay, reschedule, immutable source snapshot and human edit conflict
drafts_test.go       private lifecycle, replay, preserved native content, human revisions, schedule races
drafts_failures_test.go upload progress on failures, incomplete completion, uncertain read-back and wrong owner
errors.go            Slack code → class, uncertain/conflict failures with attempt id and state, stored failure replay
files.go             send with files: prepare (cap, --blocks/--broadcast refused), share ts via files.info polls, file check
files_test.go        three-step order, reply with file, failures before Slack, not-sent vs uncertain, share never seen, replay
helpers_test.go      fixture: bound store, fakeslack workspace + writes, real client, reads, applier; seed, decode
journal_integration_test.go confirmed send/edit/react/delete recording, attempt replay and unchanged reaction suppression
local.go             applyLocal (own bounded ctx), confirm keeping unapplied events, retryLocal on replay, local_pending
messages.go          Send/Reply (files via attach), Edit, Delete; locate via history or replies; text normalized (&amp;, <links>)
messages_test.go     send/reply/broadcast stored at once, edit/delete stored and unstored replies, checks, normalText
mutate.go            Mutator, Login (pinned scope), run: reservation, replay, pinned send, 90 s budget, recheck, apply, record
mutate_test.go       reservation first, duplicate, replay, stale/relogin, lost reply, mismatch vs unread, spent budget, local_pending
personal_test.go     saved add/complete/remove, missing item sends nothing, reminders (text, message), unsupported method, marks
reactions.go         React: before/after diff of the login's reactions (Slack stores aliases canonically)
reactions_test.go    alias add/remove/unchanged, read-before-write failure, reacted table
read.go              Mark: conversation via conversations.mark, thread via subscriptions.thread.mark; client.counts/parent check
saved.go             Later writes: saved add/complete/remove, reminders add/complete/delete; saved.list walks; lookup before delete
sections.go          section create/rename/move/delete (built-ins refused in send), channels add/remove; get read-back
sections_test.go     lifecycle with sidebar order, built-ins refused, unknown section not_found, bulkUpdate mismatch → conflict
```
<!-- END FILE TREE -->

## Attempt rules

- Attempt SQL and types live in `internal/store/attempts`; mutation services own the transaction boundaries.

- A new write is one `operation{send, check}` passed to `run`; never call Slack outside `send` and `check`.
- `send` runs once, after the reservation commits. A Slack read inside `send` before the write (as `React` does)
  fails the attempt as not sent, which is true.
- Only the reservation is generation-gated (`WriteTeam`); later moves use `Store.Write` so a sent write is always
  recorded.
- `send` runs under `slackapi.PinGeneration` of the consented session: a re-login since reservation sends nothing.
- Apply runs before the confirmed move; failures are served as `local_pending: true`.
  Failed message and DM-open events (store-ordered, safe late) are kept on the attempt (`local`); a replay of that
  attempt id applies them again without Slack. Membership and reaction events are not kept: no ordering fence.
