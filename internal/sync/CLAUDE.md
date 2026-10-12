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
crawl.go                      per-login crawl state, planAll (unjoined only when idle), wake timer, floors, live flag, rates
crawl_integration_test.go     (integration) synthetic workspace stopped mid-hydration, reopened, finished; no re-fetch
crawl_test.go                 membership via coverage, unbounded segment paging, resume, thread re-fetch, plan limit
helpers_test.go               env: fakeslack Workspace + bound temp store, test Login
history.go                    one unit per conversation: segment pass (hydration first), legacy cursor mapping, floor cap + reopen, kept range, fence
historycap_test.go            floor caps, raise/lower, threads below floor, rejoin; unjoined override: per kind, 0, raise, leaving
integrity_test.go             write fence by generation, older replay, rejoin restarts hydration, identity gate, cursors, authors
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
progress.go                   `sync progress` log lines per login: on a settled phase or ring change, every 5 min while pending; statusAttrs
progress_integration_test.go  (integration) first crawl: a line per phase and ring, idle last; 7d ETA and msg rate; last segment after a raise
progress_test.go              phase lines once per phase, settle collapses short phases, timer only while pending, pinned attrs
rates.go                      per-login rates for this run: tier ETA from the first pending observation, 60 s message ring (wrote, fill, planned)
rates_test.go                 anchor, no ETA until done moves, cumulative rate, floor raise re-anchors, planner resets finished tiers, ring window
reconcile.go                  reconcile unit: history from gap start (raised to the floor), writePage/absence tombstones, changed/target threads, Reconciled
reconcile_test.go             recovery and current, waits for feed, empty pagination, old thread, late gaps, restart, flip
rings_test.go                 scheduler rings: rotation a page at a time, next rank held, slow page skipped, backoff skip, snapshot
repair.go                     repair unit (ClassRepair) after an outage: UnrepairedOutage, conversation queue + durable cursor, finish/extend, planRepair, progress
repair_legs.go                legs: thread view and search raise threads (whole refetch), 5-day re-read page with per-page tombstones; refused legs skipped
repair_test.go                older changes, owed repair, unjoined-gap gating, cursor resume, outage extension, refused legs
priority_test.go              paused schedulers process completions, resume planning and stop on cancellation
purge.go                      age purge: PurgeCutoffs from History, ClampCursors raises history cursors to the cutoff
purge_test.go                 recovery never below the floor, cursor clamp, cutoffs per kind, mid-hydration purge finishes at the cutoff
scheduler.go                  priority classes, rings (rotation, rank gate), bounded steps, foreground pause, backoff, re-plan, phase/ring
scheduler_test.go             class order, preemption at page boundary, re-plan on change, worker cap, backoff, keep/drop, failure log, phase hook
segments.go                   history segments (7d, 30d, minimum, 2x minimum, floor), segment of a row, kind groups, ring order, planHistory
segments_test.go              segment ends, ring/group/unjoined order, rotation across crawls, legacy cursors, thread turn and hold
service.go                    Syncer: crawl + feed + progress log per login, feed_down/feed_stopped on the bus, ReadState, Replan, DropFeed, FeedFrames
status.go                     Status: per-login wire.SyncLogin; running, stateOf, counts (segment tiers vs per-kind floors, repair), rates
status_test.go                segment counts, hydration ends the first, capped rows vs the current floor, raise → re-capped, planner agreement
threads.go                    replies drain per thread target; not_in_channel on unjoined freezes
ts.go                         slackTS (second precision), tsSeconds
unjoined.go                   unjoined passes: first read back to the floor, rescans when due, not_member freeze, planner (last ring; none at 0)
unjoined_integration_test.go  (integration) join, public leave, private leave observed by later runs; nothing refetched
unjoined_test.go              join keeps coverage, rejoin hydrates first, leave→rescans, private freeze, rescans, gating, preemption, flip fence
users.go                      users.info for message authors missing locally, one per step; users.list listing (start time)
```
<!-- END FILE TREE -->

## Rules

- Priority classes are declared once in `scheduler.go`. New work joins a class through a `Planner`; never edit the scheduler to add a unit.
- Planners derive units from durable rows (coverage, checkpoints, messages), never from in-memory events, so a restart or a membership flip re-plans correctly. One unit per key; `history/<conversation>` is the history unit.
- A write that changes coverage state calls `tx.MarkCoverage()` (`SetMembership` does it itself) so the scheduler re-plans.
- History paging steps `latest` down to the stored floor, not Slack's cursor; the floor and coverage commit with each page.
- Member history is one segment pass per conversation from now to its floor. Segments (`segments.go`) order the work, not
  the pages: pages have no lower bound, and a page that crosses a segment end marks coverage so the unit re-plans into
  its next ring. Hydration is the first segment.
- History units rotate in rings: rank = segment × groups + group (DMs and group DMs, then channels); unjoined public
  channels are one ring after every segment. The scheduler starts a ring only when every lower ring is empty, running
  units included. Ring order comes from `coverage.stepped_at`, so a re-plan or restart continues the rotation.
  Pending thread targets hold a conversation in the ring of their newest parent's segment until they drain.
  With two workers the rotation is work-conserving: a slow page does not stop the rest of its ring.
- A history unit reads the membership revision (`store.MembershipCheckpoint`) before anything else and commits every write,
  thread pages included, through `history.commit`, which drops the write when a flip bumped the revision.
- Reconcile units run only while the feed is live, in the first planning group. A feed down transition (start included)
  opens a disconnect gap per member conversation before reconnecting; a reconciliation closes only gaps opened before it
  started, so a later outage keeps its own gap.
- Thread targets come from the database (`latest_reply` newer than the `replies:<ts>` checkpoint); a pass finishes only after its threads drain.
