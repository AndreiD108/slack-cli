# smoke

The live smoke lane (build tag `smoke`) against the dedicated workspace SmokeWorkspace, run by
`make test-smoke`. Only this harness operates that workspace; never a work workspace, never by hand.

## Scope

Everything under `test/smoke/`: the harness package and the lane files. No nested CLAUDE.md.

## File tree

Use this tree as a map — scan it to find the parts your task touches, then go straight there.

<!-- BEGIN FILE TREE -->
```
harness/            lane API and run lifecycle; untagged, its unit tests run in `make test`
  auth.go           live renewal preserves verifier/settings, invalid-cookie rollback, isolated registry checks
  auth_browser.go   (smoke_browser) human login, PTY output capture, GUI handoff and owned-root cleanup checks
  auth_browser_test.go (smoke_browser) PTY capture/restoration, Wayland handoff and preserved Slack isolation
  cleanup.go        Stack: cleanups newest first, every step runs, panics become failures
  failure_test.go   workspace refused before any run state, failed daemon launch, cleanup exit code, composed redaction
  direct.go         direct mutations and delivery reads while the daemon is stopped (xoxc from the web page)
  harness.go        Setup (once per run: workspace guard, build, roots, daemon, login, team guard), Stop/Start/RestartDaemon, Finish, RequireTeam
  harness_test.go   cleanup order, redaction, team guard, env isolation, roots containment, run ids
  lane.go           Lane: serial lock, cleanups, Exec/Run/Doc, ExecMutation/Mutate/SlackCall (guard + consent), ArchiveChannel, DropFeed, FeedFrames
  process.go        Roots and from-scratch env, go build of the working tree, CLI exec, daemon start/stop
  redact.go         Redactor: run secrets (raw, URL-encoded), tokens, cookies, websocket URLs, JSON body fields
  runid.go          RunID per run; Name prefixes fixture names
  stream.go         Lane.Stream: stream command as a process; Next record, Interrupt (SIGINT → exit code, stderr)
  team.go           SHA-256 pins of the smoke host and team id; CheckWorkspace (before login), CheckTeam
drafts_test.go       ordinary draft CLI lifecycle, private attachment, local reads, occupied composer and stale conflicts
drafts_probe_test.go native version fence and scheduled transition regression
drafts_files_probe_test.go private attachment and native schedule regression, no file sharing
drafts_pages_probe_test.go draft pagination regression: next_ts and active-id listing
drafts_publish_probe_test.go native text/file send-now protocol, ordinary/scheduled draft consumption
drafts_publication_test.go CLI publication, formatted thread attachments, restart replay and no later scheduled duplicate
drafts_scheduling_test.go schedule/reschedule/edit/cancel, stopped-daemon delivery and near-send cancellation outcomes
auth_test.go        login lane: status/list/health, renewal with sync disabled, history settings and failed-cookie rollback
auth_browser_test.go  (smoke + smoke_browser) human guided login, same identity/history, renewed generation
drafts_browser_test.go  (smoke + smoke_browser) human channel/thread composer checks, native send, PNG evidence and share readback
feed_events_test.go event-shape lane: run-id channel events vs testdata/events fixture keys; frames dump env var
feed_test.go        shared feed/watch post and reaction; client drop, offline edit, gap closed by reconcile
files_test.go       files lane: send/reply with text + PNG uploads, download each back by id, bytes equal, re-download conflict
webhook_test.go     local receivers, fixture message/reaction batches, duplicate payload, replacement and restart
inbox_test.go       independent inboxes; fixture batch replay across restart, duplicate ack, filter/reset/delete isolation
index_test.go       index lane: after the crawl and drain, every stored message chunked, FTS per tier matches, version stored
main_test.go        ordered TestSmoke subtests, purge last; TestMain cleanup failure fails the run
journal_test.go     fixture-scoped retained event checks for mutation and feed/reconcile lanes
mutations_test.go   write lane: run-id channel send/reply/edit/react alias/delete, leave + join, self-DM send
personal_test.go    organization lane: run-id channel saved/reminder/read mark+unmark (thread too)/section lifecycle
monitoring_test.go  monitoring lane: run-id channel alert card; override on → found by --monitoring only, get shows it; auto moves back
search_test.go      search lane: run-id channel thread + message with a run word; plain, --channel, --user, --since/--until, --mode, --all; no_match
agepurge_test.go    age purge lane: 60-day floor, unjoined 0, consented purge; no unjoined or non-exempt old message left
attachments_test.go attachment lane: link unfurl and quoted message read as summaries; --full reactions members; --full on search refused
readiness_test.go   feed-connected versus globally reconciled waits; scoped general-channel and per-conversation current waits
enumerate_test.go   reads lane helper: exact reply enumeration with author/date/type/current-membership filters
reads_test.go       read lane: posted thread; ID/URL reads, conversations, members, history, get, replies with freshness
repair_test.go      one restart: offline reply recovered, gaps repaired, repair legs served, search freshness restored
restart_test.go     recovery search checks: current, no footer/gaps, reconciled after restart
storage_test.go     final lane: private files, one purge, rebound login/workspace and serving reads
sync_test.go        crawl lane: sync status goes idle (waitSyncIdle); general channel and DMs covered (archive read-only)
unjoined_test.go    unjoined lane: left run-id channel read unjoined (probe stored, unjoined FTS), rejoin → joined tier + FTS
vector_test.go      vector lane, in-process (no daemon, no Slack): sentinels stable, keyword-free semantic query hit, --mode semantic order + knee
watch_test.go       feed-lane helpers: subscribe, assert shared post/reaction, SIGINT cancellation
```
<!-- END FILE TREE -->

## Credentials

`make test-smoke` sources `~/.config/slack-cli-smoke/env` (mode 600, outside the repo, never copied or
committed). It exports `SLACK_CLI_SMOKE_XOXD` (URL-decoded `d` cookie), `SLACK_CLI_SMOKE_CONSENT`, and
`SLACK_CLI_SMOKE_WORKSPACE`. A missing variable fails every lane; nothing skips. The vector lane also needs
`SLACK_CLI_SMOKE_VECTOR_DSN` (a Postgres database with pgvector ≥ 0.8) and an embedder socket
(`SLACK_CLI_SMOKE_EMBED_SOCKET`, default `$XDG_RUNTIME_DIR/waysearch/embed.sock`); without them it fails.
Vector dimensions are detected from service replies (supported range 64–4000).

## Human browser lane

`TestGuidedAuthentication` uses the additional `smoke_browser` tag. It is separate from the unattended
suite: compile with `go test -c -tags 'smoke smoke_browser' -o <private-path> ./test/smoke`, then run that
binary with `-test.run '^TestGuidedAuthentication$' -test.v` in a human terminal after sourcing the smoke env.
The harness pins SmokeWorkspace, keeps its isolated registry/daemon, and disables preset-cookie login
for this one command. Select the browser option, sign in, quit the temporary browser and confirm identity; no passwords are automated. No terminal,
no supported browser, or selection of cookie entry fails this browser-specific check, never skips it.

The same binary also provides `-test.run '^TestNativeDraftComposer$' -test.v`. Run it inside this
repository with `SLACK_CLI_SMOKE_BROWSER_EVIDENCE` set to an existing private directory outside Git.
It creates channel and thread drafts with synthetic text and PNG files, prints only their
test-workspace links, then waits for attachment/preview/formatting checks and native sends. Save cropped PNGs at the printed paths; JSON records
bind those screenshots to harness-owned draft, file and message IDs. API readback checks content,
file shares and draft consumption. Review the images before recording the chain gate as passed.

## Adding a lane

- Register live lanes as named subtests in `TestSmoke` (`main_test.go`), before `ArchivePurge`; never `t.Parallel()`.
- Start each lane with `harness.NewLane(t)`. Each selected subtest must work from a fresh archive. Pacing comes from the daemon.
- Select a lane with `-run '^TestSmoke/Reads$'`; vector verification remains the separate `TestVector`.
- Wait for the fixture/resources a lane needs. Reserve workspace-idle/reconciled waits for crawl, index, and recovery assertions.
- Changes to Slack go only through `Mutate`/`ExecMutation`, or `SlackCall` for fixtures no command makes yet (smoke
  route allow-list in `internal/daemon/httpapi/smoke.go`): they re-check the pinned team and hold the consent code.
  Ordinary `drafts create/edit/delete` instead call `RequireTeam` before `Doc`/`Run`/`Exec`: no consent flag is permitted.
- Name fixtures with `RunID.Name`; call `Cleanup` right after creating one, before asserting on it. Cleanup
  steps run after the test context ends, so they use `Exec`/`ExecMutation` with the context they receive.
- Remove a channel fixture with `ArchiveChannel` (leave, then archive). Archiving as a member leaves a member
  conversation nobody can leave, and every one of them is crawled at the start of each run.
- Print command output only through `Redact`. A free-plan gap is `Unsupported`, never a skip.
