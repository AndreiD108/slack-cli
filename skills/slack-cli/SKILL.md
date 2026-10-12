---
name: slack-cli
description: Read, search, and act in Slack through the `slack-cli` command — find messages, read channels, DMs, and threads, reply, send, react, edit or delete with the human's consent code, download or upload attachments, watch a channel or thread live, manage unpublished drafts without consent, and manage saved items, reminders, read state, and sidebar sections. Use when the user asks about Slack content or wants something done in Slack ("what did Ana say about the release in Slack", "reply in that thread", "watch #deploys for replies"). Not for writing Slack apps, bots, or Slack API code.
---

# slack-cli

`slack-cli` is a Slack client built for agents. A daemon, installed and run by the human, holds the
Slack session and a local archive of the workspace; every `slack-cli` command talks to that daemon.

Exact flags and reply fields live in each command's `--help`, which is authoritative: read the leaf
help before you use a command for the first time. Help is free: it never touches the network or the
daemon. This skill is the map and the rules.

## Ground rules

- **Reads are local.** `search`, `messages`, `threads`, `conversations`, `members`, `saved`,
  `reminders list`, `sections list`, and `drafts list|get` answer from the archive, never from Slack, and never wait for
  sync. There is no "fetch live" flag and no "sync now" command; sync runs on its own.
- **The archive grows toward full history but is never guaranteed complete.** Every read reply
  carries `freshness`; read it before you tell the user something does not exist (see Trusting a
  result).
- **Reads take ids; message reads also take Slack URLs.** Turn a name into an id with `conversations resolve <name>` or
  `members resolve <name>`. Resolvers match exactly and never guess; several matches mean you pick
  by id, kind, or email, never by position. `messages list --user` also takes exact author names. Writes, `search`, and `watch` accept an exact name,
  `#name`, or `@member` (that member's DM).
- **Output.** A finite command prints one JSON document on stdout. `watch` prints NDJSON. A failure
  prints nothing on stdout and one `{"error":{class,message,next_step,details}}` line on stderr.
  Do what `next_step` says; it names the command or the human action that fixes the failure.
- **Logins.** Commands act for the active login. `slack-cli auth list` shows the logins;
  `--login <name>` picks another one for a single command.
- **Human authentication only.** Relay `slack-cli auth login <workspace>` to the human. It opens
  an arrow-key menu offering a temporary browser or hidden cookie entry from an existing browser; Enter confirms the choice.
  The browser option requires the human to sign in, then quit that browser to finish.
  Never obtain cookies, automate sign-in,
  or run `auth reset-consent` for the human. Renewal keeps the consent code; only the human can reset it.
  Successful login and daemon health do not mean the archive is ready. Use `slack-cli sync status --pretty`
  for a human progress snapshot; normal reads still return immediately.

## Common flows

| Goal | Commands | Fields to carry forward |
|---|---|---|
| Enumerate stored messages by author, date, type, or current membership | `messages list [filters]` | flat `items`, `next_cursor`, and scope-wide `freshness`; no relevance cuts |
| Find something said | `search <words> [filters]` | `results[].conversation`, message `ts` and `thread_ts`, `files[].id` |
| Find an alert or a build notification | `search <words> --monitoring` | the same; `tiers` says which tiers were searched |
| Read a channel or DM | `conversations resolve <name>` then `messages history <id>` | match `id`; message `ts`; `thread_ts` on parents with `reply_count > 0` |
| Read a thread | `threads replies <conversation-id> <thread_ts>` | the parent comes first, then replies oldest first |
| Read a period of a conversation, replies included (such as a week of a DM) | `messages history <id> --since <start> --until <end> --replies` | a reply's `thread_ts` feeds `threads replies`; a `thread` freshness block with `replies_pending` marks a thread not fully stored |
| Read around a message (after a search hit) | `messages around <conversation-id> <ts>` | `container` says whether the neighbours are its thread or the top level; `anchor: true` marks the message asked for |
| Reply in a thread | `messages reply <conversation> <thread_ts> --text ... --consent-code <code>` | `thread_ts` is the parent's ts; the ts of a message with no replies starts a thread on it |
| Post to a channel or person | `messages send <conversation> --text ...`; for a person with no DM yet, `conversations open --member <member>` first | `conversation` from `open` |
| Look up a person | `members resolve <name or email>` | `id` feeds `search --user`, `--dm`, and `conversations open --member` |
| Page a list | rerun with `--cursor <next_cursor>` and the same arguments | `next_cursor` is absent on the last page |

Given a Slack link, pass it as one quoted argument to `messages get` or `messages around`
for that exact message, `threads replies` for its thread, or `messages history` for its
conversation. Do not add a positional timestamp. Workspace archive and app-client links
work only with the active or explicit `--login` workspace; a mismatch never switches
logins. History ignores the linked message time; use `--since` and `--until` for bounds.
A channel-only link works for history, not for a message or thread. These reads remain local.

Message text is Slack mrkdwn: `<@U123>` mentions a member, `<#C123>` a channel. `members get U123`
names an id you meet in text. Bot and integration posts carry their content in `attachments[]`
(`kind` card, link, quote, or app; `title`, `url`, `text`, `fields`): read it as part of the message.
A `quote` is another Slack message; its `conversation` and `ts` feed `messages get`.

`messages list` includes all stored conversations by default, including unjoined, monitoring,
archived, and retained left-private ones. It filters authors by id or exact name, and membership
by the login's current stored state. Follow `next_cursor` with the same login and filters to
enumerate matching messages, replies included. Pages read current state, not a frozen snapshot;
finishing them proves only that you traversed stored data, not complete Slack history.

Message records are compact. `messages list|history|get|around` and `threads replies` take `--full`
for the full stored record (reaction members, file title and permalink). There is no raw Slack
message to get; `--full` is the most there is.

## Trusting a result

Each `freshness` block covers one scope (a conversation, a thread, or a directory such as
`members`). The `state` field tells you how far to trust absence:

| state | Meaning | What you can claim |
|---|---|---|
| `current` | Stored history matches Slack and live updates are applied | Messages after `oldest_ts` are stored, subject to the notes below |
| `hydrating` | History is still being fetched (latest 30 days first, then older) | Recent messages are likely present; older ones may be missing |
| `stale` | The live feed is down; recent changes may be missing | Say the data may be behind |
| `gap` | A known missing range is waiting for reconciliation | Say messages in that range may be missing |
| `partial` | Frozen; `reason` says why: `left_private` (the login left this private channel), `not_member` (Slack shows only name and topic to non-members), `plan_limit` (the workspace plan hides older history) | Only what is stored exists for you |

- `older_remaining: false` means Slack returns nothing older than `oldest_ts`. With `reason:
  plan_limit`, older messages may exist but are out of reach.
- `history_floor_ts` with `older_remaining: true` means the crawl stopped at the login's history
  cap (default 60 days before the login; `sync status` shows `history_days` and the floor, and
  counts such conversations as `capped` within a history tier's `done`, apart from `exhausted`
  ones that Slack has nothing older for). Slack
  holds messages older than `oldest_ts` that were never fetched; tell the user, and that a human
  can raise the cap with `slack-cli sync enable --history-days <N>` (fetches only the difference,
  and those conversations count as remaining until fetched; lowering deletes nothing, so
  `oldest_ts` can be older than the floor).
  A public channel the login is not in uses `--unjoined-history-days <N>` instead when the human
  set it (`sync status` shows `unjoined_history_days`; at 0 those channels are not read at all, so
  their stored history stays as it was).
- A thread block with `replies_pending: true` is missing replies that Slack has.
- After the daemon was down (restart, network drop), `current` returns once the messages posted
  meanwhile are re-read. Edits, reactions, deletes, and thread replies made during the downtime on
  older messages come back through a repair pass that follows: it re-reads the last 5 days of every
  conversation and recovers replies in threads up to 60 days old (`sync status` shows a `repair` tier
  until it is done). Changes made during the downtime to anything older than that are not recovered.
- Public channels the login has not joined have `partial_by_design: true`: no live updates, read
  again about once a day (`rescanned_at`).
- A `conversation` block with `count` and no `conversation` stands for that many conversations at
  once; each of its fields holds for every one of them (the worst state, the latest `oldest_ts`).
- `slack-cli sync status` shows overall progress per login (`--format prose` when the user wants
  to read it; `--pretty` is a progress snapshot for a human). When a scope is not `current`, tell the user "not found in what is stored so far",
  not "it does not exist". Never wait or poll for sync
  to finish unless the user asks you to.

## Writes and the consent code

Commands that change Slack need `--consent-code <code>`, except ordinary `drafts create|edit|delete`.
That exception never permits publication, scheduling, or file sharing. Only the human knows the code;
each login has its own.

- Ask the human for the code when you first need to write. Use it only for the writes the human
  asked for. Never write it to a file, a note, or memory, and never guess one.
- A class `consent` failure means the code is missing or wrong: ask the human again.
- Each write is recorded as an attempt before it is sent, sent once, then read back from Slack.
  A success reply carries `attempt_id`.
- A failure carries `details.attempt_id` and `details.attempt_state`:
  - `failed`: the requested write did not complete. Fix the cause that `next_step` names before a new
    attempt. Draft failures can retain private uploads; inspect their IDs first.
  - `uncertain` or `unknown`: Slack may have applied it. **Do not run the write again.** Do the check
    `next_step` names (a read, or `slack-cli attempts get <attempt_id>`) first.
- `--attempt-id <id>` with an earlier attempt's id returns that attempt's recorded outcome and never
  sends again. Rerunning without it is a new write: a second message, a second reply.
- Class `conflict` on a write: a revision or destination changed, or the read-back disagrees.
  `details.observed`, when present, holds what Slack has. Review before a new attempt.
- A reply with `local_pending: true`: Slack has the change, the archive does not yet. Reads catch up
  through sync; do not repeat the write.

Writes: `messages send|reply|edit|delete`, `reactions add|remove`, `conversations open|join|leave`,
`saved add|complete|remove`, `reminders add|complete|delete`, `read mark|unmark|mark-thread|unmark-thread`,
`sections create|rename|move|delete|add|remove`. Edit and delete work only on the login's own
messages.

## Search

`slack-cli search <words>... [filters]` searches stored messages. Use `--format prose` to read
results compactly (it keeps ids and ts); use the default JSON when you need to pass fields on.

- Words are ORed and matched as whole words: "deploy" does not match "deployed". Search the word
  forms you expect, for example `search deploy deployed deploying`. `--all` requires every word.
  The default searches by words and meaning together; `--mode keyword` searches words only (exact
  terms, names), `--mode semantic` meaning only. A person's name also matches every message they
  wrote, so narrow a name search with `--dm`, `--channel`, or `--all` and a second word.
- Default scope: every channel, private channel, DM, and group DM the login is in, except
  monitoring conversations. `--include-unjoined` adds public channels the login is not in. A
  `--channel` that names an unjoined or monitoring conversation searches it without a flag.
- Monitoring conversations are alert and notification feeds: nearly every stored message is a
  bot post (`conversations get` shows `monitoring: true`). Their cards are indexed by keyword
  only and searched only with `--monitoring`, which searches them alone. Reach for it when the
  question is about an alert, a build, or a deploy notification ("did the pager fire for X",
  "which job failed last night"); `tiers` in the reply names what a search covered, so a
  `no_match` with `tiers: ["joined"]` has not looked there. `--monitoring` and
  `--include-unjoined` do not combine. `conversations monitoring <conversation> on|off|auto`
  overrides the rule for this archive (no consent code; nothing changes in Slack); the move
  shows in search within a minute.
- Narrow with `--channel`, `--user <member>`, `--dm <member>`, `--kind channel|private|dm|group_dm`,
  `--since`, `--until`. Repeating a flag means "either"; different flags must all match. All direct
  conversations: `--kind dm --kind group_dm`.
- Results group by conversation, then ISO week, day, and unit. A unit is a retrieved passage with
  its neighbours, in a `thread` or a `run` of top-level messages; `position` places it in its
  container, and `parent` is the thread's parent when the passage does not hold it. Text with
  `[… N chars omitted …]` is a neighbour cut short; `messages get` has it whole.
- Search locates; to read what was said, read the thread with `threads replies <conversation>
  <thread_ts>`.
- `--sort relevance` is the default.
  Sorting by newest/oldest adds bias, but does not replace relevance.
  Results are not exhaustive and may omit the newest or oldest match. Narrow with
  `--since` and `--until` when a particular time range matters.
- Search returns at most 100 relevant units; `--limit N` keeps the best N units.
- `truncated: true` means matches were left out. `dropped` counts matches omitted from results;
  narrow the query with a channel, user, or date range to see more.
  `retrieval_capped` names the retrieval that hit its cap, so more matches exist: rerun with a
  tighter filter.
- `freshness` has a block per result conversation. The conversations a filter named without a
  result (with no results, every searched conversation) share one block with `count`; a single one
  keeps its own block. Search omits recovery gaps and `gap_pending`; `state` is absent when
  recovery is the only coverage warning, not replaced with `current`. Recovery progress belongs
  in `sync status`, not a caveat on each search result.
- `status`: `ok`, `degraded` (results, but a match may be missing right now; `footers` say
  where), or `no_match`. Footers: `hydrating` (`count` conversations are fetching history, have
  their feed down, or are not fully indexed; `conversations` lists at most 10 of them), `semantic_unavailable` (meaning-based
  matching is off right now; keyword results only), `embedder_changed` (meaning-based matches may
  be missing while the index rebuilds automatically from the archive after a model or dimension
  change; keyword search remains available).
- On `no_match` or a thin result, say "not found in what is stored" unless every searched scope
  is `current`, no `hydrating` footer is present, and the time range is after each scope's
  `oldest_ts`. Search also covers only the default scope unless you widened it.

## Named inboxes

Named inboxes track independent positions in this archive's permanent change journal. They are
local subscriptions, not Slack's activity inbox or message folders. Only webhook set needs consent.

- `inbox create <name>` starts with changes recorded after this command. Use `--since <timestamp>` for
  replay, or `--cursor <cursor>` from another inbox in the same archive and team/user identity.
- `--since` means when the daemon recorded a change, not the message's original Slack time.
  Dates mean midnight UTC. Requests before recording began return `start.adjustment` with
  `requested_at`, `effective_at`, and the exact effective `start.cursor`.
- `inbox list` and `inbox get <name>` show selection, acknowledged `cursor`, `pending_count`,
  collection/acknowledgement timestamps, and delivery state. Counts are matching changes, not
  messages. Null timestamps mean the operation has not occurred.
- `inbox read <name>` returns an immediate batch (default 100 events; `--limit` sets 1–1000).
  Process `items`, then call `inbox ack <name> --cursor <ack_cursor>` with its one token.
  Reading does not advance progress. A crash before ack can repeat processing; use stable
  `event_id` values to deduplicate. Ack covers the whole batch, even if you use only
  three items out of 100. Empty `items` with an `ack_cursor` still needs ack.
- Until ack, reads keep the same `batch_id` and event membership, even after restart or a changed
  limit/filter. Each `message` is current local content and can change on repeat reads; deleted
  or unavailable content does not remove the event reference. `freshness` describes referenced
  conversation coverage, not complete Slack change history. Inbox counts describe retained local work.
- An attached webhook blocks CLI read and ack; remove it first. Mode changes invalidate old
  acknowledgement tokens. Duplicate ack never consumes a later batch. Position `cursor` values
  can seed another inbox; only `ack_cursor` acknowledges a batch.
- `inbox update <name> --event-type <type>` replaces selection without moving progress. Create
  defaults to all event types; help lists them. Selection changes do not alter a pending batch.
- `inbox reset <name> [--since ... | --cursor ...]` repositions and invalidates outstanding
  acknowledgement state; without a start, it moves to now. `inbox delete <name>` removes only
  that subscription. Neither removes journal entries or messages.

History starts at local recording and holds references to current message state, not reconstructed
versions. It cannot include unseen changes. Subscriptions survive restart and same-user login
renewal or renaming; explicit archive purge removes them and invalidates old cursors.

### Webhook delivery

Use `inbox webhook set <name> --url <https-url> --consent-code <code>` to approve
one receiver. Optional `--bearer-file <path|->` reads a secret without returning it;
set replaces all settings, including authentication. HTTP is allowed only on loopback.
Default batching is 100 selected events or 30 seconds since the first selected event;
`--batch-size` and `--max-wait` change these. No empty request is sent.

The receiver gets a versioned JSON batch with `batch_id` and `ack_cursor`. It must
process or durably accept the batch before returning 2xx JSON echoing that exact cursor.
Delivery is at least once; deduplicate by batch_id. Retries send the same body, even after
restart. Requests time out after 15 seconds. Failed deliveries retry automatically, with
increasing delays, until acknowledged. A longer Retry-After is honored.

`inbox webhook pause|resume <name>` retains the approved endpoint and pending work;
`remove` returns to immediate CLI pull. A paused webhook still blocks CLI read/ack.
Replacement/removal cancels the old request but cannot undo the receiver's effects.
Local delivery continues with Slack sync off or credentials expired; removing the login,
purging the archive, or stopping the daemon stops its worker. Inspect `inbox get` for
`webhook.last_failure`, `attempt_count`, `next_retry_at` and `last_delivered_at`.
Read `inbox webhook set --help` before setting up a receiver.

## Watch

`slack-cli watch` streams live changes as NDJSON until it is stopped. Run it as a background process
and read its stdout line by line; it never exits on its own while the feed is healthy.

- Select with `--conversation <id or name>` and `--thread <conversation>:<thread_ts>` (both
  repeatable; an event matches if it is in any of them), and `--kinds` (a comma list of `messages`,
  `replies`, `reactions`, `membership`, `conversation`, `users`). With no `--conversation` or
  `--thread`, it watches the whole workspace, which is noisy.
- A watch starts now and never replays. To catch everything, start the watch first, then read
  `messages history` or `threads replies` for what came before. A new message can then appear in
  both; an `event`'s `ts` names the message it affects, so edits and reactions repeat a `ts` and
  are not duplicates.
- Records by `kind`: `subscribed` (first line; `feed_live: false` means events start when the feed
  connects), `event` (`type`, `group`, `conversation`, `thread_ts`, `ts`, then `message` for a
  change about a message: the stored message after the change, as `messages get` returns it; or
  `member` for a membership or users change), `gap` (events were missed: read
  `messages history --since <from_ts or at>` once that conversation's freshness is `current`), and
  the last lines `login_expired` or `closed`, after which the command fails with a `next_step`.
- Read markers are not watchable.

## Attachments

- Download: `slack-cli files download <file_id> --out <path>`. `file_id` is `files[].id` from a
  message or search result. `--out` is a new file path or an existing directory; an existing file is
  never replaced (class `conflict`). The body goes only to disk. No consent code is needed.
- Upload: `messages send` or `messages reply` with `--file <path>` (repeatable) and `--text` as the
  caption; `--file-title` sets titles by position. Not with `--blocks` or `--broadcast`. The upload is
  a write, so it needs the consent code. The reply's `files` holds the new file ids.

## Drafts

- `drafts list` and `drafts get <id>` read ordinary and scheduled drafts locally. Carry `id` and the
  exact `version` into edits, deletes, sends, and schedules. `state` distinguishes ordinary from scheduled;
  `scheduled_at` is the publication time. Scheduled edit/delete requires the existing consent code.
- `drafts create <conversation>` uses an empty composer. An existing human or CLI draft makes it
  conflict; inspect that draft instead. `--thread-ts` selects a reply, with optional `--broadcast`.
- `drafts edit <id> --version <version>` replaces text with `--text` (Slack mrkdwn) or native rich text
  with `--blocks` (JSON file or `-` stdin). Omitted content, formatting, destination, and files stay
  unchanged. A concurrent human change causes conflict, not an overwrite.
- `--file` adds private attachments; `--file-title` sets titles by position. `--remove-file <id>`
  detaches a reference. `drafts delete <id> --version <version>` removes a draft; for a scheduled draft,
  add `--consent-code` to cancel publication. Neither operation deletes Slack files. Scheduled edits
  keep the publication time; cancellation fails if Slack has already sent the draft.
- `drafts send <id> --version <version> --consent-code <code>` publishes now, including native files,
  formatting, and thread/broadcast context. Sending a scheduled draft consumes its schedule too.
  Avoid editing the draft in Slack while this command runs; edits made while sending may not be included.
  `state: sent`, `conversation`, and `ts` confirm the message. If `cleanup_pending` is true, the
  draft may still exist in Slack: inspect it there, do not send again or delete a changed draft.
- `drafts schedule <id> --version <version> --at <instant> --consent-code <code>` schedules or reschedules
  on Slack. Use an absolute RFC 3339 time with Z or an explicit timezone offset and whole seconds.
  Choose at least two minutes ahead for transit time and at most 120 days ahead. Success confirms
  acceptance, not delivery; Slack delivers without the daemon. A missing draft alone does not prove delivery.
- Drafts refresh from Slack about every 30 seconds while connected. In `freshness`, `current`
  means a recent complete refresh; `hydrating` means the first refresh is in progress; `stale`
  means the last refresh was incomplete, late or failed, or Slack is disconnected.
  Draft text is absent from message search and watch events.
- Ordinary draft writes need no consent code but still use durable attempts. Reuse the same
  `--attempt-id` to replay without uploading again; `attempts get` retains private upload IDs and
  their stages after failures. A `local_pending` draft reply can be replayed to retry local storage.

## Saved items, reminders, read state, sections

Each group's `--help` describes its ids and fields. What surprises agents:

- Reminders are items in Slack's Later list. `reminders list` shows Later items with a due time.
  `reminders complete|delete` take the `id` from that list; a reminder on a saved message has no id,
  so use `saved complete|remove <conversation> <ts>` for it.
- Saved messages are named by `<conversation> <ts>`; there is no separate saved-item id.
- Read markers show as `last_read` on `conversations get` and `threads replies`; `last_read` is
  absent when the archive does not know the marker.
- Sections are selected by `id` from `sections list`, never by name. A `sections remove` on a section
  whose `conversations_truncated` is true can end `uncertain`; check with `attempts get <id>`.

## Errors

Every failure has `next_step`; do it. By class:

| class (exit) | Do this |
|---|---|
| `usage` (2) | Fix the arguments; read the command's `--help`. An ambiguous name lists `details.candidates` |
| `auth` (3) | The login expired or is missing. Only the human can log in: relay the `slack-cli auth login <workspace>` step from `next_step`. Do not run it yourself; the human signs in through a browser or hidden manual entry |
| `consent` (4) | Ask the human for the consent code of that login |
| `not_found` (5) | Resolve the name to an id, or check freshness: it may not be stored yet |
| `conflict` (6) | The target already exists (downloads) or Slack disagrees with the write; read `details` |
| `remote` (7) | Slack refused. `details.unsupported: true` means this browser session cannot use that Slack feature |
| `daemon` (8) | The daemon is not running or is out of date. Relay `next_step` (a `systemctl` or `launchctl` command) to the human; never start the daemon yourself |
| `internal` (1) | A bug; report the message to the user |

## Not available

These do not exist in this version; do not search the help for them:

- Canvases, Lists, pins, bookmarks, tabs, followed threads, favorites, custom emoji lists.
- File listing, sharing, or deleting beyond send and reply attachments; clips.
- Forwarding or sharing messages; mentions or activity inbox queries.
- Your own profile, status, presence, or do-not-disturb; user groups.
- Workflows, slash commands, shortcuts, message actions, huddles and calls, Slack AI features.
- Workspace administration, app installation, OAuth, and raw Slack API calls.
- Summaries: the CLI returns messages; you do the reading.
