# sync

The daemon's per-login hydration: a priority scheduler whose work units are planned from the store's
coverage rows, and the bootstrap, history, and users units that fill the archive from Slack.

## Scope

Everything under `internal/sync/`. No nested CLAUDE.md.

## File tree

Use this tree as a map — scan it to find the parts your task touches, then go straight there.

<!-- BEGIN FILE TREE -->
```
bootstrap.go                  auth.test, userBoot plan, client.counts, conversations.list (membership), users.list
convert.go                    Slack conversation/user/message → store rows, reactions, file metadata, ts helpers
crawl.go                      per-login crawl state, planners (bootstrap, users, history by recency), plan-limit reason
crawl_integration_test.go     (integration) synthetic workspace stopped mid-window, reopened, finished; no re-fetch
crawl_test.go                 membership via coverage, window→full paging, recency order, resume, thread re-fetch, plan limit
helpers_test.go               env: fakeslack Workspace + bound temp store, test Login
history.go                    window/full passes stepping latest=floor, checkpoint + coverage per page, thread drain
integrity_test.go             write fence by generation, older replay, rejoin restarts window, identity gate, cursors, authors
scheduler.go                  Class order, Unit, Planner, Scheduler: 2 workers, preempt between steps, backoff, re-plan
scheduler_test.go             class order, preemption at page boundary, re-plan on change, worker cap, backoff, keep/drop
service.go                    Syncer: session service per login, Status (state, tiers, messages, oldest, last error)
users.go                      users.info for message authors missing locally, one per step
```
<!-- END FILE TREE -->

## Rules

- Priority classes are declared once in `scheduler.go`. New work joins a class through a `Planner`; never edit the scheduler to add a unit.
- Planners derive units from durable rows (coverage, checkpoints, messages), never from in-memory events, so a restart or a membership flip re-plans correctly. One unit per key; `history/<conversation>` is the history unit.
- A write that changes coverage state calls `tx.MarkCoverage()` (`SetMembership` does it itself) so the scheduler re-plans.
- History paging steps `latest` down to the stored floor, not Slack's cursor; the floor and coverage commit with each page.
- Thread targets come from the database (`latest_reply` newer than the `replies:<ts>` checkpoint); a pass finishes only after its threads drain.
