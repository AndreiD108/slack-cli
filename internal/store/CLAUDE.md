# store

The daemon's content database: one SQLite file (`modernc.org/sqlite`, WAL) with a single writer, a
read-only pool, embedded forward-only migrations, typed repos, team bindings, purge, and the
`pending_changes` queue that feeds the search index, plus the permanent local change journal. See `../../CLAUDE.md` for the wider system.

## Scope

Everything under `internal/store/`, including `attempts/` and `userstate/`. No nested CLAUDE.md.
Coverage state lives in `internal/coverage`,
which this package calls inside its transactions.

## File tree

Use this tree as a map — scan it to find the parts your task touches, then go straight there.

<!-- BEGIN FILE TREE -->
```
attempts/                   mutation ledger, inspected snapshots and private upload progress; caller-owned transactions
  snapshot.go               pin inspected remote content once before a reserved attempt writes
  uploads.go                private file IDs and confirmed upload stages retained on each attempt
  attempts.go               reserve/replay, guarded moves, local events, restart uncertainty, Get
  attempts_test.go          reserve dedupe, stale generation writes nothing, state order, open → uncertain after reopen
userstate/                  saved items, read markers, sidebar sections and drafts; refresh and observation fences
  saved.go                  Later items: ReplaceSaved, UpsertSaved (date_updated fence), DeleteSaved (fenced), SavedItems (filters, paging)
  markers.go                conversation/thread read markers: ReplaceReadMarkers, SetReadMarker, GetReadMarker
  sections.go               sidebar sections: Replace, Upsert (last_updated fence, Slack-style relink), Delete (tombstone), channels, order
  drafts.go                 native draft snapshots, active paging, terminal/absence observation fences
  drafts_refresh.go         durable draft polling state: start, stale, complete-list timestamp
  changes.go                per-resource last change time; refresh commits begun earlier refused (ErrRefreshRaced)
  userstate_test.go         saved/deletion fences, replace/filters/paging, markers replace, raced refreshes, section order, relink
  drafts_test.go            complete-snapshot fence rejects delayed unseen-ID replay, user scope and later observations
  helpers_test.go           bound store fixtures for user-state repository tests
migrations/                 numbered schema steps, embedded; append only
  0001_initial.sql          workspaces, bindings, conversations, members, users, messages, reactions, files, coverage, ...
  0002_live.sql             gaps.from_ts (where reconciliation pages from), thread-parent partial index
  0003_attempts.sql         attempts: one row per remote mutation, state, Slack summary, stored outcome, unapplied local events
  0004_personal.sql         saved_items (+ saved_deleted fences), read_markers, sections (+ sections_deleted), personal_changes
  0005_index.sql            chunks (+ messages, users), FTS5 per tier, embed_backlog, chunker_versions; pending user op
  0006_archive.sql          archive: one random id per archive (keys its rows in the shared vector database)
  0007_history_cap.sql      coverage.history_capped: the pass stopped at its history floor, not at Slack's end
  0008_drop_gap_before.sql  coverage rebuilt without gap_before_from/to (a CHECK named them): closed gaps rows are the downtime record
  0009_monitoring.sql       conversations.monitoring (+auto), messages.bot_post backfilled from raw, chunk tables rebuilt with a monitoring tier
  0010_message_content.sql  messages.bot_name + attachments (summaries JSON), backfill_progress (0011's resume point)
  0011_drop_message_raw.sql after the Go backfill: drop backfill_progress, DROP COLUMN raw and blocks
  0012_gap_repaired.sql   gaps.repaired_at (null on a closed disconnect gap: repair owed) + partial index
  0013_message_enumeration.sql  partial indexes for live messages ordered by team/timestamp and team/author/timestamp
  0014_drafts.sql           draft content and absence fences, polling status, attempt upload progress
  0015_attempt_snapshots.sql immutable inspected draft content on mutation attempts
  0016_journal.sql           permanent change references, scoped recording starts and purge epochs
  0017_inboxes.sql           identity-bound subscription progress, selection, generations and operational state
  0018_inbox_batches.sql     frozen pending batches, selection and acknowledgement generations, durable ack receipts
  0019_inbox_webhooks.sql    approved destination, encrypted bearer, frozen payload and retry state on inbox rows
  0020_coverage_stepped.sql  coverage.stepped_at: last history step, orders the history rings
  0021_journal_purged_through.sql  journal_scopes.purged_through, purged_recorded_at: positions and recording times survive age purge
journal.go                  scoped positions, counts, bounded matching collection, retained pages, recording and wakeups
journal_content.go          semantic message/attachment comparison; excludes derived thread state and file access metadata
journal_identity_test.go    time ties, restart, scoped counts/cursor fences, purge/rebind and migration without invented history
journal_test.go             semantic edits, reaction diffs, replay suppression, rollback, signals and permanent retention
reactions_repo.go           snapshot reaction differences through individual add/remove transitions
enumerate_repo.go           ListMessages: cross-conversation filters, --contains, ts/conversation keyset, replies included
enumerate_repo_test.go      all-scope defaults, intersections, timestamp ties, tombstones, reply timestamps
agepurge.go                 TeamTx.PurgeOlder: delete by cutoff with journal, chunks, rebuilds + vector reset; coverage clamp
agepurge_select.go          Cutoffs, per-conversation cutoff and victim temp tables, thread-whole rule, threads kept
agepurge_test.go            thread rule, per-kind cutoffs, unjoined all, FTS gone, rebuilds once, coverage clamp, journal positions and times
backfill.go                 0011's Go step: text with blocks folded in, bot_name, attachments from raw, batched by rowid, resumable
backfill_test.go            interrupted backfill resumes from its progress row; columns filled, raw and blocks dropped, tombstone empty
bindings.go                 Bind: one user per team, generation update, BindingConflictError
bindings_test.go            generation rejection, second user refused, purge one team only, every table but archive has team_id
checkpoints_repo.go         SetCheckpoint / Checkpoint / Checkpoints (one kind, by conversation; both also on TeamTx): durable sync cursors ("" = team-wide)
coverage_signal.go          CoverageChanged broadcast after commits that change coverage state; Tx.MarkCoverage
compact.go                  Size (file + WAL), Compact: VACUUM + WAL truncate (retried while busy) on the open archive under the write slot
compact_test.go             Compact shrinks the archive after deletes, empties the WAL, keeps rows
contains.go                 slack_contains SQL function (Unicode case fold, Slack escapes) and the --contains clause on text/attachments
contains_test.go            literal %/_, case fold, escapes, attachment title/fields, replies, tombstones, keyset, intersections
conversations_repo.go       Conversation(s) (filters, name/id paging), UpsertConversation (joined via SetMembership), members, memberless group DMs
files_repo.go               FileShares: stored live messages sharing a file id, newest first, url_private_download
history_repo.go             History (top-level or replies, --contains), Replies, StoredReplies, Around, NewestTS, Reactions, MessageFiles
history_repo_test.go        replies by their own ts in a window; Around per container, edges, tombstones
membership.go               Kind, Tier, TierOf (only tier derivation: monitoring > unjoined > joined), UnjoinedPublic, SetMembership (only joined writer)
membership_test.go          tier table, repeat no-op, join/leave public/private outcomes, kind change
messages_repo.go            Message upsert/WriteMessage (idempotent on the content columns, edit order, revision), tombstones, children, ThreadTargets
live_repo.go                LiveCheckpoint; live writes: EditMessage, NoteReply, NoteLatestReply, SetThreadState, reactions; TimelineTS/ReplyTS
measure_test.go             (build tag measure) migrates the archive copy at ~/tmp/slack-cli-measure (destructive) and vacuums it, timing both
messages_repo_test.go       idempotency, edit ordering, revision, tombstones, pending row in the change's tx
migrate.go                  embedded migrations, optional Go step per version (own transactions, resumable), refuse a newer database
monitoring.go               Monitoring setting (auto|on|off), Monitored/Tier, SetMonitoring (queues tier), BotPosts, SetMonitoringAuto
thread_state_test.go        NoteLatestReply: raises latest_reply and a count lower bound into a thread target, no-ops, top-level parent
monitoring_test.go          effective flag table, override queues tier moves, auto moves only under auto, bot post counts, 0009→0011 backfill
open.go                     Open: private dir/file, archive flock, escaped URI, writer + query_only pools, FTS5, migration log, start signal
open_test.go                migrate, permissions, URI chars in path, second owner refused, panic rollback, newer schema, FTS5
pending.go                  Op (user: names changed), enqueue in change tx, Changed, PendingChanges, Ack/RequireChanges, Collapse
pending_test.go             per-container collapse, consumer writing during drain, drain after a crash, user name changes
purge.go                    Purge: delete a team from every table with team_id, counts per table, then a backlog reset
search_repo.go              search reads: TopLevelTS, indexed ThreadTS, MessagesAt and ArchiveID
search_repo_test.go         thread parent inclusion, deduplication, reply ordering and tombstones
users_repo.go               UpsertUser (new/renamed → user change), Users (filters, handle/id paging), User, MissingUsers (authors without a row)
vacuum.go                   Vacuum (`slack-cli vacuum`): lock, free-space and schema checks, VACUUM, file size before/after
vacuum_test.go              refusals (no archive, daemon holds the lock, low disk, unmigrated), freed pages returned
wal_integration_test.go     (integration) readers see whole batches during a write burst
writer.go                   Write (single slot, rollback on panic), WriteTeam (binding generation check), Tx, TeamTx, Scope
```
<!-- END FILE TREE -->

## Repository ownership

- `attempts` owns the mutation ledger. Reservation uses `*store.TeamTx`; completion and restart recovery use ungated `*store.Tx` so re-login cannot prevent recording a sent write.
- `userstate` owns saved items, markers, sections, drafts and refresh fences. Both subpackages use caller-owned transactions; migrations, purge, journal and search writes stay in `store`.

## Write rules

- All writes go through `Store.Write` or `Store.WriteTeam`; never call either inside the callback (the slot is
  held, so it deadlocks). Login services write with `WriteTeam(rt.Scope())`; a replaced session gets
  `ErrStaleGeneration`.
- `conversations.joined` changes only in `SetMembership`; the search tier comes only from `TierOf`.
- Every message change and tier change enqueues a `pending_changes` row in the same transaction. The one
  consumer (task 015) acks with `Tx.AckChanges` in the transaction of its derived write.
- Every new table needs a `team_id` column: `Purge` finds tables by that column, and a test fails otherwise.
- Slack timestamps are TEXT; compare them with `compareTS` in Go, plain text order in SQL.

## Journal rules

- Inbox subscription SQL lives in `internal/inbox`; journal SQL stays here. `TeamTx.CountJournal` shares the subscription transaction.
- Store message/reaction seams record transitions in the archive transaction, independently of the search queue and watch bus. Never record from search revisions: derived thread state is not a content edit.
- `message_created` means first observed locally, including old history. The journal holds references and change metadata, not historical bodies. Deletion cleanup emits one message deletion, not user reaction removals.
- Events remain until a team purge or an age purge (`PurgeOlder`) deletes their message. Age purge raises `journal_scopes.purged_through`
  and `purged_recorded_at`, so positions at deleted rows stay valid and recording times stay monotonic. No consumer, acknowledgement, elapsed time, or draft operation removes them. Recording starts at migration for existing bindings, or at first binding for a new team; migration invents no old events.
- Positions include archive ID, team/user and a random scope epoch. Reauthentication preserves the epoch; purge/rebind changes it. Use transaction-level `Journal`/`JournalAt` when storing a consumer start.
- Recorded milliseconds never decrease, even across clock regression or restart. `JournalAt` returns the last sequence strictly before the requested instant; equal-time events remain included and ordered by sequence.
- Take `JournalChanged` before querying. Notifications only wake consumers; retained queries are authoritative. The journal preserves observed local transitions, not edits missed during outages or bounded recovery.
