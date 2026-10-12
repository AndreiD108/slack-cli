# sync

The daemon's per-login synchronization: a priority scheduler whose work units are planned from the store's
coverage rows; the bootstrap, history, users, and reconcile units that fill and repair the archive from
Slack; and, in `live/`, the websocket feed that applies changes as they happen.

## Scope

Everything under `internal/sync/`, `live/` included. No nested CLAUDE.md.

## File tree

Use this tree as a map — scan it to find the parts your task touches, then go straight there.

<!-- BEGIN FILE TREE -->
```
bootstrap.go                  auth.test, userBoot plan, client.counts, conversations listing (membership), users listing
crawl.go                      per-login crawl state, planAll (unjoined only when idle), wake timer, planners, historyDone/capRaised (shared with status), live flag, rates
crawl_integration_test.go     (integration) synthetic workspace stopped mid-window, reopened, finished; no re-fetch
crawl_test.go                 membership via coverage, window→full paging, recency order, resume, thread re-fetch, plan limit
helpers_test.go               env: fakeslack Workspace + bound temp store, test Login
history.go                    one unit per conversation: window/full passes, history floor cap + reopen, kept range merge on join, revision fence
historycap_test.go            full/unjoined pass stops at the floor, raise resumes capped rows only, lower keeps rows, threads below floor, rejoin
integrity_test.go             write fence by generation, older replay, rejoin restarts window, identity gate, cursors, authors
live/                         per-login feed: websocket connection, frames applied through internal/apply, disconnect gaps
  decode.go                   frame → apply.Event kind (message subtypes), conversation and ts a frame touches
  feed.go                     Feed: Run, Status (state, since, unhandled types), Drop, Frames (smoke); apply failure opens a gap, feed goes on
  feed_test.go                startup gap, applied event + drop gap from live checkpoint, unhandled/failed/unknown, stale session
  fixtures_test.go            replays every testdata/events capture in order: handled, no gaps, end state
  gaps.go                     OpenDisconnectGaps (every member conversation, one tx), apply_failed gap
  slackws/                    one login's websocket: handshake, hello, pings, reconnect_url, backoff, drop; frames to caller
    slackws.go                Run, Endpoint, Options (OnDown/OnLive/OnFrame/Fatal), missed pong, goodbye/error, scrubbed dial errors
    slackws_test.go           hello and frames, down before reconnect, missed pong, reconnect_url, rejected session, backoff
live_integration_test.go      (integration) fake socket: live events, drop, Slack changed while down, reconciled back to current
repair_integration_test.go    (integration) fake socket: old edits/deletes/reactions/replies and a followed-thread reply while down, repaired after reconnect
membership.go                 conversations listing (start time); refresh: hourly, unknown id, feed live after listing; group DM members
membership_test.go            relist after the feed goes live, group DM members read once
personal.go                   personal units: hourly refresh; drafts every 30 s at bootstrap priority, transient errors retry
personal_test.go              first/stale/live/age refreshes; draft poll timing, history priority and transient retries
progress.go                   `sync progress` log lines per login: on a settled phase change and every 5 min while pending; statusAttrs (ETA, msg rate)
progress_integration_test.go  (integration) first crawl: a line per phase, idle last; window ETA and msg rate; full pending after a floor raise
progress_test.go              phase lines once per phase, settle collapses short phases, timer only while pending, pinned attrs
rates.go                      per-login rates for this run: tier ETA from the first pending observation, 60 s message ring (wrote, fill, planned)
rates_test.go                 anchor, no ETA until done moves, cumulative rate, floor raise re-anchors, planner resets finished tiers, ring window
reconcile.go                  reconcile unit: history from gap start, writePage/absence tombstones, changed/target threads, Reconciled
reconcile_test.go             recovery and current, waits for feed, empty pagination, old thread, late gaps, restart, flip
repair.go                     repair unit (ClassRepair) after an outage: UnrepairedOutage, conversation queue + durable cursor, finish/extend, planRepair, progress
repair_legs.go                legs: thread view and search raise threads (whole refetch), 5-day re-read page with per-page tombstones; refused legs skipped
repair_test.go                older changes, owed repair, unjoined-gap gating, cursor resume, outage extension, refused legs
priority_test.go              paused schedulers process completions, resume planning and stop on cancellation
scheduler.go                  priority classes, bounded steps, foreground pause, backoff, re-plan and phase updates
scheduler_test.go             class order, preemption at page boundary, re-plan on change, worker cap, backoff, keep/drop, failure log, phase hook
service.go                    Syncer: crawl + feed + progress log per login, feed_down/feed_stopped on the bus, ReadState, Replan, DropFeed, FeedFrames
status.go                     Status: per-login wire.SyncLogin; running, stateOf, counts (tiers vs current floor, repair, freshness, messages), rates
status_test.go                tier counts, capped rows judged against the current floor, raise → pending → re-capped, planner agreement
threads.go                    replies drain per thread target; not_in_channel on unjoined freezes
ts.go                         slackTS (second precision), tsSeconds
unjoined.go                   unjoined passes: first read back to start, rescans when due, not_member freeze, planner
unjoined_integration_test.go  (integration) join, public leave, private leave observed by later runs; nothing refetched
unjoined_test.go              join keeps coverage, leave→rescans, private freeze, rescan period, gating, preemption, flip fence, thread refusal
users.go                      users.info for message authors missing locally, one per step; users.list listing (start time)
```
<!-- END FILE TREE -->

## Rules

- Priority classes are declared once in `scheduler.go`. New work joins a class through a `Planner`; never edit the scheduler to add a unit.
- Planners derive units from durable rows (coverage, checkpoints, messages), never from in-memory events, so a restart or a membership flip re-plans correctly. One unit per key; `history/<conversation>` is the history unit.
- A write that changes coverage state calls `tx.MarkCoverage()` (`SetMembership` does it itself) so the scheduler re-plans.
- History paging steps `latest` down to the stored floor, not Slack's cursor; the floor and coverage commit with each page.
- A history unit reads the membership revision (`store.MembershipCheckpoint`) before anything else and commits every write,
  thread pages included, through `history.commit`, which drops the write when a flip bumped the revision.
- Reconcile units run only while the feed is live, in the first planning group. A feed down transition (start included)
  opens a disconnect gap per member conversation before reconnecting; a reconciliation closes only gaps opened before it
  started, so a later outage keeps its own gap.
- Thread targets come from the database (`latest_reply` newer than the `replies:<ts>` checkpoint); a pass finishes only after its threads drain.
