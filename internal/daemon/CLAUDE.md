# daemon

The long-running process: `Run` wires paths, socket, store, sessions, and the sync service, and
`httpapi` holds the routes. Route types live in `internal/ipc/wire`; rules are in the Daemon IPC
contract of `../../CLAUDE.md`.

## Scope

Everything under `internal/daemon/`. No nested CLAUDE.md.

## File tree

Use this tree as a map — scan it to find the parts your task touches, then go straight there.

<!-- BEGIN FILE TREE -->
```
daemon.go                     Run: paths, listen, store, search indexer, vector addon (when set), bus + applier, sync service, sessions, routes, serve
daemon_test.go                Run lifecycle on temp socket/data/config dirs; smoke routes gated by the smoke root
integration_test.go           (integration) health/reload via client, flush per NDJSON line, shutdown drain
purge.go                      purger: archive purge in the window (halt logins, stop index, delete, compact), result handoff
server.go                     Serve: http.Server on the listener; streams end at shutdown, finite requests drain
httpapi/                      routes and middleware; route types live in ipc/wire
  content.go                  Content: read routes (expired login admitted), search, conversations/monitoring override (no consent)
  daemon.go                   Lifecycle: GET /v1/health (+ vector addon state), POST /v1/reload
  drafts.go                   local draft reads; isolated consent-free ordinary create/edit/delete wrapper with pinned session
  webhook.go                  consented destination setup, local pause/resume/remove, bounded body decoding
  inbox.go                    local inbox management, durable read/ack, current-state rendering and selected-login identity
  files.go                    GET /v1/files/download: attach.Fetch for the request's login (Streaming, no consent)
  httpapi_test.go             protocol 426, health, reload, JSON 404, panic, streaming stop, NDJSON flush
  mutations.go                Mutations: consented POST write routes → mutate.Mutator; GET /v1/attempts/get
  middleware.go               Handler: panic recovery, protocol check, maintenance window, JSON 404 for unknown endpoints
  personal.go                 saved/reminders/sections GET reads on Content; consented saved/reminders/read/sections writes on Mutations
  smoke.go                    SmokeRoutes: consented allow-list and upload probe, Slack error codes; feed/drop and feed/frames
  smoke_integration_test.go   (integration) call needs consent, refuses unlisted methods
  stream.go                   Streaming wrapper (ends on shutdown or purge; ShuttingDown/Purged tell it from a client leaving), NDJSON
  sync.go                     GET /v1/sync/status: every login or ?login=; consented POST /v1/sync/purge
  watch.go                    GET /v1/watch: resolved filter, bounded queue per watcher, gap/end records, sync-off refusal
  window.go                   Window: maintenance admission (health, sync status open), drain, stream end; Purging failure
  window_test.go              closed window refuses, keeps health/status open, drains reads, ends streams, reopens
  workspaces.go               POST /v1/workspaces/purge: delete a login's workspace archive (local, no consent)
```
<!-- END FILE TREE -->
