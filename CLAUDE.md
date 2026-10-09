# slack-cli

Agent-facing Slack CLI (`slack-cli`): one Go binary that is both the client commands and a long-running
daemon that owns the Slack connection, a local SQLite archive, and search. Agents are the only readers
of command output; humans only authenticate and manage the daemon.

## Scope

Overview of the whole repository except subtrees with their own CLAUDE.md. Child CLAUDE.md files:
`internal/auth/CLAUDE.md`, `internal/cli/CLAUDE.md`, `internal/daemon/CLAUDE.md`, `internal/fakeslack/CLAUDE.md`, `internal/ipc/CLAUDE.md`, `internal/mutate/CLAUDE.md`,
`internal/slackapi/CLAUDE.md`,
`internal/store/CLAUDE.md`, `internal/sync/CLAUDE.md`, `test/smoke/CLAUDE.md`.

## File tree

Use this tree as a map — scan it to find the parts your task touches, then go straight there.

<!-- BEGIN FILE TREE -->
```
cmd/                     executable entrypoints only
  slack-cli/             the one binary
    main.go              signal context + cli.Execute; version set by ldflags
    main_test.go         re-exec every --help under the sandbox; proves each violation kind is killed
    sandbox_linux_amd64_test.go  seccomp filter: kill on socket, exec, or filesystem change (all threads)
    sandbox_other_test.go        other platforms: sandbox unsupported, help test fails loudly
    setup.go             process dependency wiring (side-effect free)
docs/                    pre-implementation design docs; read-only, deleted when milestone 1 closes
internal/                application packages
  apply/                 one path from a normalized change to store + bus: handler registry, Slack event handlers
    apply.go             Event, Target, Result, Registry (one handler per kind), Applier: write in team tx, publish after commit
    apply_test.go        message kinds, duplicates, older edit, reply order, unknown message → gap, membership, unknown conversation
    conversations.go     membership (own only), joined/left/created/rename/archive, im/mpim open; id-or-object channel field
    conversations_test.go  created/joined/archive, private-channel equivalents, im and group-DM opens
    convert.go           Slack conversation/user/message → store rows, reactions, file metadata; WriteMessage
    messages.go          message, message_changed/deleted/replied; parent reply state; live checkpoint; event-only keys stripped
    slack.go             Slack() registry, reactions, user_change/team_join, known, openGap (joined, inside coverage)
  attach/                file bodies to and from Slack: external upload + share, download to a path; bodies never stored
    attach_test.go       download to dir/file, no clobber, no temp left, refusals, sign-in page (auth vs not_found), host check
    download.go          Save: temp file beside target, link into place (never replaces), sign-in HTML detection, safe names
    fetch.go             Fetch: file id → stored shares → download URL; failure mapping, auth.test probe on sign-in page
    upload.go            Prepare (abs, regular, non-empty, size cap, titles), Share: upload URL + bytes per file, one completion
  auth/                  encrypted login registry and `auth login` ceremony — see internal/auth/CLAUDE.md
  bus/                   in-daemon event bus for watchers
    bus.go               Event (kind, login, team, user, conversation, thread, ts, payload), Subscribe, Publish, Len
    bus_test.go          fan-out, cancel, nil bus
    filter.go            watch groups per kind (thread change = reply), feed lifecycle kinds, Filter.Match (login+team+user)
    filter_test.go       group per kind, identity fence, conversation/thread union, thread parent, lifecycle pass-through
    queue.go             Queue: per-watcher bounded buffer; drops past size → one Gap per run; feed marks never dropped
    queue_test.go        overflow → one gap with count and ts range, gap before next event, marks merged, Next wait/cancel
  cli/                   command tree, global flags, output modes, `auth`/`sync`/read/`files` groups, `watch` — see internal/cli/CLAUDE.md
  config/                path resolution, daemon settings, smoke-root detection, daemon start/restart next steps
    paths.go             socket/data/config resolution: SLACK_CLI_* → XDG → platform default; sun_path cap
    paths_test.go        resolution table per platform, rejected values
    service.go           StartStep/RestartStep next-step text for an absent or stale daemon
    settings.go          daemon settings: per-file upload cap (SLACK_CLI_UPLOAD_LIMIT_MB, default 100 MB)
    settings_test.go     upload cap default, MB values, rejected values
    smoke.go             smoke env names, SmokeRoot: SLACK_CLI_SMOKE=1 + config override + .smoke-root marker
    smoke_test.go        smoke root accepted only with all three conditions
  consent/               consent seam for mutation routes
    consent.go           Verifier interface, X-Consent-Code, Require middleware (before body read)
    consent_test.go      missing, wrong, verified code
  coverage/              coverage and gaps tables: states, membership transitions, gap open/close (caller's tx)
    coverage.go          State, Row, Ensure, OnMembership (hydrating / stale / partial left_private; newest kept), Get
    coverage_test.go     missing row, gap close keeps the first close time
    gaps.go              gap reasons; OpenGap (current/stale → gap), CloseGap, OpenGaps, GapOpen, GapFence, Reconciled (id fence)
    list.go              List: coverage rows with kind, joined, archived, created, newest stored ts, last rescan
    progress.go          BeginPass, Reach, FinishWindow (hydrating → stale), Exhaust (plan_limit), Rescanned, Freeze (not_member)
  daemon/                long-running process: Run, Serve, httpapi routes and middleware — see internal/daemon/CLAUDE.md
  fakeslack/             fake Slack HTTP + websocket server and workspace simulator for tests — see internal/fakeslack/CLAUDE.md
  failure/               structured error, classes, exit codes, stderr writer
    failure.go           Error, New (non-empty next step), From, Write
    failure_test.go      pinned exit codes, stderr shape, conversion rules
  ipc/                   CLI↔daemon transport: socket, client, wire types — see internal/ipc/CLAUDE.md
  mutate/                remote writes: reserve attempt → send once → read back → record → apply locally — see internal/mutate/CLAUDE.md
  output/                stdout contracts
    format.go            --format json|prose flag, ProseAnnotation
    output.go            WriteDocument: buffered {"schema","kind",...} document
    output_test.go       byte-exact document/stream shapes, flush per line
    stream.go            StreamWriter: flushed NDJSON {"kind",...} records; Forward passes a daemon record through
  reads/                 read commands from the store: rows → wire records, ts cursors, freshness per scope; never Slack
    conversations.go     list (name order, DMs first), get (+ history freshness), resolve, OneConversation (exact one); DM/group DM members
    directory_test.go    conversation and member filters, paging, resolve matches and not_found next steps
    freshness.go         freshness blocks: conversation (stale without live feed), directory (current if listed since feed live)
    freshness_test.go    block per state, feed off, gap_before when current, unjoined partial by design, directory
    helpers_test.go      seeded bound store: users, channels, DM, group DM, messages
    members.go           list, get, resolve; member record (profile email/title/tz); id → name lookup
    messages.go          history (top-level, newest first), get (tombstone shown), thread replies (parent first)
    messages_test.go     history paging/bounds, foreign cursors, tombstone get, replies parent first + pending, rendering
    reads.go             Reader, Scope (team, workspace, feed live since, listing starts), conversation freshness, paging
    render.go            message records: reactions, files, mentions/links from text and blocks (rich text, mrkdwn), authors, permalink
  resolve/               exact name → identity resolvers; every candidate, never a silent pick
    resolve.go           Members (id/handle/display/real/email), Conversations (id, #name, @member DMs), ProfileOf
  session/               daemon's per-login runtimes: credentials, client, services, expiry, archive binding
    archive.go           bind each login to its team at reload (another user's archive blocks it), PurgeWorkspace
    archive_test.go      second user blocked until purge, re-login moves the write scope, purge restarts services
    expiry_integration_test.go  (integration) invalid_auth from fakeslack expires login, Route answers auth
    http.go              LoginOf header, consent Verify (1 s failure delay), Consented (verified scope pinned), Route
    http_test.go         Consented: missing/wrong code or unknown login refused before the body; verified generation passed
    runtime.go           Runtime: Credentials, client, Scope, service start/halt (no overlap), expiry/blocked stop services
    runtime_test.go      interleavings: expiry before start, stale rejection, slow workers, Close waits
    session.go           Manager: Register services, Reload (restart on new generation), expire (one place), Login(s), Close
    session_test.go      lifecycle: enable/disable/expire/re-login/remove/close, stale rejection, Verify
  slackws/               one login's websocket: handshake, hello, pings, reconnect_url, backoff, drop; frames to caller
    slackws.go           Run, Endpoint, Options (OnDown/OnLive/OnFrame/Fatal), missed pong, goodbye/error, scrubbed dial errors
    slackws_test.go      hello and frames, down before reconnect, missed pong, reconnect_url, rejected session, backoff
  slackapi/              daemon's Slack HTTP client: pacing, retry, redaction — see internal/slackapi/CLAUDE.md
  sync/                  per-login sync: scheduler, coverage planners, crawl and reconcile units, live feed — see internal/sync/CLAUDE.md
  store/                 SQLite archive: single writer, migrations, repos, bindings, purge, pending_changes — see internal/store/CLAUDE.md
test/                    live test lanes
  smoke/                 smoke harness and lanes against SmokeWorkspace — see test/smoke/CLAUDE.md
.golangci.yaml           golangci-lint v2: explicit linter set, gofumpt + goimports
Makefile                 build (ldflags version), test lanes, lint, fmt, vet
tools.go                 build-tag import pins for vendored deps
```
<!-- END FILE TREE -->

## Discipline

- Source code files cap at ~500 lines (tests included). Split by concern if crossing.
- Above rule applies even to files you have not authored yourself. If you touch it, you fix it.
- A directory's listing — its files and its subdirectories with their one-liners — reads as the complete picture of one module at that level.
- CLAUDE.md file trees mirror reality. Update the relevant CLAUDE.md in the same change as a file add/remove/rename/repurpose.
- Tree descriptions: few words, elliptical, what the file is or a rough overview of its contents — not a sentence; ≤120 chars.
- Directories with their own CLAUDE.md get a folder summary, not a recursive tree.

## Go rules

- Module `github.com/AndreiD108/slack-cli`, Go 1.26, vendored deps (`-mod=vendor`). Run `go mod tidy && go mod vendor` when deps change.
- Stack: cobra + pflag, stdlib HTTP/JSON, `golang.org/x/term`, testify, gotestsum, golangci-lint v2. Keep the implementation self-contained and follow the conventions in this repository.
- Layout: `cmd/<entrypoint>/{main.go,setup.go}` only; packages under `internal/`. Command groups live in `internal/cli/<group>/` subpackages and use `internal/cli/command` helpers; the root `cli` package registers them.
- Root map keeps one line per package under `internal/`; a package gets its own child map once it passes about 15 rows.
- Use the `LSP` tool (gopls) and `go doc` for navigation instead of reading dependency trees.
- Before commits: `golangci-lint fmt ./... && golangci-lint run ./...` (`make lint` checks without writing).
- Linters: errcheck, govet, ineffassign, staticcheck, unused, errorlint, bodyclose, noctx, testifylint, revive (exported rule only); formatters gofumpt, goimports.

## Agent output contract

- Finite command: one JSON document on stdout, `{"schema":"slack-cli/v1","kind":<kind>,...payload}`, written only on success. Declare with `command.Finite`. Payload fields never use `schema` or `kind`; the document writer fails on them at run time.
- Stream command: NDJSON on stdout, one `{"kind":...}` object per line, flushed. Declare with `command.Stream`.
- Failure: stdout empty (a stream keeps its records so far), one `{"error":{"class","message","next_step","details"?}}` line on stderr. `failure.New` panics on an empty next step; next_step names the command or action that resolves it.
- Reads answer from the local store only, never Slack, and never wait for sync. Every reply that relies on local state
  carries `freshness`: an array with one `wire.Freshness` block per scope (`conversation`, `thread`, `conversations`,
  `members`). Fields, pinned by `wire/content_test.go`: `scope`, `conversation`, `thread_ts`, `state`
  (current|hydrating|stale|gap|partial), `reason` (partial: left_private|not_member|plan_limit), `oldest_ts`,
  `older_remaining`, `newest_ts`, `reconciled_at`, `gap_pending`, `gap_before` {from,to}, `partial_by_design`,
  `rescanned_at`, `replies_pending`, `listed_at`. Build blocks in `internal/reads`; agent-facing meanings live in
  `content.readsHelp`.
- List pages carry `next_cursor`: an opaque `wire.Cursor` (base64url JSON: command, scope, boundary ts, direction),
  refused as usage by any other command or scope.
- Exit codes are stable: internal=1 usage=2 auth=3 consent=4 not_found=5 conflict=6 remote=7 daemon=8 canceled=130.
- `--format json|prose` is global, default json; a command opts into prose with `output.ProseAnnotation`, others reject it as usage.
- Mutations and `auth remove` register `--consent-code` via `command.RequireConsent`; every other command rejects the flag.
  The daemon checks the code (a missing one included) before it reads the body.
- Mutations go through `internal/mutate` and carry an attempt id (`--attempt-id`, default fresh); a reused id replays the
  recorded outcome. Failures carry `details.attempt_id` and `attempt_state` (failed|uncertain|unknown); uncertain and
  unknown name `attempts get <id>` and forbid a blind rerun. A read-back that contradicts the write is `conflict` with
  `details.observed`.
- `--login <name>` is global (`command.Login`); without it the active login applies. Login-scoped daemon calls send it as `X-Slack-CLI-Login` (`client.Call.Login`).
- Help is plain text, exit 0, and never authenticates, starts the daemon, creates state, or touches the network. `cli.Dependencies` fields must be functions called only inside command bodies; the help audit fails otherwise.
- No color, spinners, tables, or decorative prose; human text only in the `auth` group.

## Daemon IPC contract

- HTTP/1.1 over the Unix socket from `config.Resolve`; no TCP, no auto-start, and no CLI fallback to Slack or the database when the daemon is absent.
- Every request carries `X-Slack-CLI-Protocol: <ipc.Protocol>`; any other value gets 426. Bump `ipc.Protocol` on any incompatible route or wire change, in the same commit, and note it here. Current: 10 (file upload on send/reply, files download).
- Non-2xx replies are `wire.ErrorEnvelope`, the stderr failure shape; the client returns the daemon's class unchanged. Transport and protocol problems become class `daemon` with `config.StartStep()` or `config.RestartStep()`.
- New endpoints: types in `internal/ipc/wire`, handlers in `internal/daemon/httpapi`, client calls through `client.Do` or `client.Stream`. Long-lived routes wrap in `httpapi.Streaming` so shutdown ends them; mutation routes wrap in `consent.Require`.
- Paths come only from `internal/config`; `slack-cli paths` (hidden) prints them for scripts.

## Slack HTTP contract

- Every Slack call goes through `internal/slackapi`: POST form to `https://<workspace>.slack.com/api/<method>` with `token=<xoxc>` and `Cookie: d=<URL-encoded xoxd>`. Slack answers `invalid_auth` to an unencoded `d`; `Session.XOXD` holds the decoded value.
- One `slackapi.Client` per login; its pace clock (1.25 s) and 429 push are shared by every caller of that login. A second client for the same login splits the budget.
- Declare each method `slackapi.Read` or `slackapi.Mutation`. Mutations are sent once: `AmbiguousError` means the write may have landed, so check Slack before retrying; `TransportError` from a mutation means it was never sent.
- `errors.Is(err, slackapi.ErrSessionInvalid)` marks a dead login. Error strings and package logs are redacted; never log or quote a reply body.
- Integration tests run against `fakeslack.New(xoxc, xoxd)` with `Options.BaseURL`; add fixtures under `internal/fakeslack/testdata/` with invented ids and text.

## Testing contract

- unit: `make test` (`gotestsum --format pkgname-and-test-fails ./...`). Go toolchain only, offline.
- integration: `make test-integration` (build tag `integration`). Local fake HTTP/websocket servers only; live Slack forbidden.
- smoke: `make test-smoke` (build tag `smoke`). Live `SmokeWorkspace` only, through `test/smoke/harness` (lane rules in `test/smoke/CLAUDE.md`); credentials come from `~/.config/slack-cli-smoke/env`, outside the repo and never committed. A missing capability is a visible failure or explicit unsupported result, never a skip.
- A test that runs `daemon.Run` sets `SLACK_CLI_SOCKET`, `SLACK_CLI_CONFIG_DIR`, and `SLACK_CLI_DATA_DIR` to temp dirs; otherwise it opens the developer's real archive and registry.
