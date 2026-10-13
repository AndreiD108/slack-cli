# slack-cli

Agent-facing Slack CLI (`slack-cli`): one Go binary that is both the client commands and a long-running
daemon that owns the Slack connection, a local SQLite archive, and search. Agents are the only readers
of command output; humans only authenticate and manage the daemon.

## Scope

Overview of the whole repository except subtrees with their own CLAUDE.md. Child CLAUDE.md files:
`internal/auth/CLAUDE.md`, `internal/cli/CLAUDE.md`, `internal/config/CLAUDE.md`, `internal/daemon/CLAUDE.md`, `internal/fakeslack/CLAUDE.md`,
`internal/inbox/CLAUDE.md`, `internal/ipc/CLAUDE.md`, `internal/mutate/CLAUDE.md`, `internal/normalize/CLAUDE.md`, `internal/reads/CLAUDE.md`, `internal/search/CLAUDE.md`, `internal/search/vector/CLAUDE.md`,
`internal/session/CLAUDE.md`, `internal/slackapi/CLAUDE.md`, `internal/store/CLAUDE.md`, `internal/sync/CLAUDE.md`, `scripts/CLAUDE.md`, `test/smoke/CLAUDE.md`.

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
internal/                application packages
  apply/                 one path from a normalized change to store + bus: handler registry, Slack event handlers
    apply.go             Event, Target, Result, Registry (one handler per kind), Applier: write in team tx, publish after commit
    apply_test.go        message kinds, duplicates, older edit, reply order, unknown message → gap, membership, unknown conversation
    conversations.go     membership (own only), joined/left/created/rename/archive, im/mpim open; id-or-object channel field
    conversations_test.go  created/joined/archive, private-channel equivalents, im and group-DM opens
    convert.go           Slack conversation/user/message → store rows (content via normalize), reactions, files, bot_post; WriteMessage
    convert_test.go      bot_post rule; content columns (folded text, bot name, summaries); metadata-only replay keeps the revision
    messages.go          message, message_changed/deleted/replied; parent reply state; live checkpoint
    slack.go             Slack() registry, reactions, user_change/team_join, known, openGap (joined, inside coverage)
  attach/                file bodies to and from Slack: external upload + share, download to a path; bodies never stored
    attach_test.go       download to dir/file, no clobber, no temp left, refusals, sign-in page (auth vs not_found), host check
    download.go          Save: temp file beside target, link into place (never replaces), sign-in HTML detection, safe names
    fetch.go             Fetch: file id → stored shares → download URL; failure mapping, auth.test probe on sign-in page
    upload.go            Prepare (abs, regular, non-empty, size cap, titles), Share: upload URL + bytes per file, one completion
    private.go           private uploads: record ID before bytes, stage ledger, complete without sharing; never delete files
  auth/                  encrypted login registry and `auth login` ceremony — see internal/auth/CLAUDE.md
  bus/                   in-daemon event bus for watchers
    bus.go               Event (kind, login, team, user, conversation, thread, ts, payload), Subscribe, Publish, Len
    bus_test.go          fan-out, cancel, nil bus
    filter.go            watch groups per kind (thread change = reply), feed lifecycle kinds, Filter.Match (login+team+user)
    filter_test.go       group per kind, identity fence, conversation/thread union, thread parent, lifecycle pass-through
    queue.go             Queue: per-watcher bounded buffer; drops past size → one Gap per run; feed marks never dropped
    queue_test.go        overflow → one gap with count and ts range, gap before next event, marks merged, Next wait/cancel
  cli/                   command tree, global flags, output modes, `auth`/`sync`/read/`files` groups, `watch`, `search` — see internal/cli/CLAUDE.md
  config/                path resolution, daemon settings, smoke-root detection, daemon start/restart/vacuum next steps — see internal/config/CLAUDE.md
  consent/               consent seam for mutation routes
    consent.go           Verifier interface, X-Consent-Code, Require middleware (before body read)
    consent_test.go      missing, wrong, verified code
  coverage/              coverage and gaps tables: states, membership transitions, gap open/close (caller's tx)
    coverage.go          State, Row (HistoryExhausted, HistoryCapped), Ensure, OnMembership (hydrating / stale / partial), Get, Rows
    coverage_test.go     missing row, gap close keeps the first close time
    gaps.go              gap reasons; OpenGap, CloseGap, OpenGaps, GapFence, Reconciled, UnrepairedOutage (+Seen), UnrepairedFrom, Repaired
    list.go              List: coverage rows with kind, joined, archived, created, newest stored ts, last rescan, last step
    progress.go          BeginPass, Reach, FinishWindow, Exhaust, Cap/Reopen, HistoryPending, Rescanned, Stepped (ring order), Freeze
  daemon/                long-running process: Run, Serve, httpapi routes and middleware — see internal/daemon/CLAUDE.md
  fakeslack/             fake Slack HTTP + websocket server and workspace simulator for tests — see internal/fakeslack/CLAUDE.md
  failure/               structured error, classes, exit codes, stderr writer
    failure.go           Error, New (non-empty next step), From, Write
    failure_test.go      pinned exit codes, stderr shape, conversion rules
  foreground/            daemon-wide search priority over background sync and index work
    gate.go              background contexts, cooperative admission, overlapping searches and cancellation release
    gate_test.go         overlapping searches, repeated release, foreground bypass and canceled waiters
  inbox/                 journal subscriptions, manual batches and approved webhook delivery — see internal/inbox/CLAUDE.md
  ipc/                   CLI↔daemon transport: socket, client, wire types — see internal/ipc/CLAUDE.md
  mutate/                remote writes: reserve attempt → send once → read back → record → apply locally — see internal/mutate/CLAUDE.md
  normalize/             Slack content and editable draft rich text — see internal/normalize/CLAUDE.md
  output/                stdout contracts
    format.go            --format json|prose flag, ProseAnnotation
    output.go            WriteDocument: buffered {"schema","kind",...} document
    output_test.go       byte-exact document/stream shapes, flush per line
    stream.go            StreamWriter: flushed NDJSON {"kind",...} records; Forward passes a daemon record through
  personal/              the login's organization resources: Later (saved + reminders), read markers, sidebar sections
    drafts.go            owned native draft conversion, ordered local observations, native events mark polls stale; no bus events
    drafts_refresh.go    bounded draft pagination, atomic complete replacement, incomplete/error freshness, raced restart
    drafts_refresh_test.go incomplete lists retain rows, complete absence, raced restart, identity refusal
    convert.go           Slack Later item → row (reminder text flattened from rich text), section → row (truncated by page cursor)
    handlers.go          apply handlers: saved_*, *_marked, thread_marked, section upsert/delete, section channels (unknown → Refresh)
    personal.go          resource names (= freshness scopes), event kinds, ResourceOf, Register
    personal_test.go     every kind registered, saved/mark/section events, truncation, rich text; fakeslack + store helpers
    refresh.go           steppable Refreshers (restart when an event raced the commit): saved, markers (counts + thread view), sections
    refresh_test.go      refresh over fakeslack: every filter read, vanished removed, raced restart, markers, sidebar replaced
  reads/                 read commands from the store: rows → wire records, cursors, freshness per scope, resolvers — see internal/reads/CLAUDE.md
  search/                search: chunker, index, keyword + dense legs, fusion, grouping, vector addon — see internal/search/CLAUDE.md
  session/               daemon's per-login runtimes: credentials, client, services, expiry, archive binding — see internal/session/CLAUDE.md
  slackapi/              daemon's Slack HTTP client: pacing, retry, redaction — see internal/slackapi/CLAUDE.md
  slackref/              Slack URL decoding and selected-login identity fence (no network)
    reference.go         archive/app-client links, exact timestamps, conversation agreement, workspace/team validation
    reference_test.go    channel/message/thread links, malformed and conflicting inputs, precision, identity mismatch
  sync/                  per-login sync: scheduler, coverage planners, crawl, reconcile and repair units, live feed, progress log — see internal/sync/CLAUDE.md
  store/                 SQLite archive, permanent change journal, search queue and purge — see internal/store/CLAUDE.md
docs/                    README media
  media/                 hero, recall, and sync GIFs shown in README.md
scripts/                 binary release preparation and shared source/binary installer — see scripts/CLAUDE.md
skills/                  agent-facing companion skills, installed by symlink into ~/.claude/skills
  slack-cli/             the only agent-facing document besides --help
    SKILL.md             doorway, ground rules, flows and field chaining, freshness, consent, search, watch, errors, non-goals
test/                    live test lanes
  smoke/                 smoke harness and lanes against SmokeWorkspace — see test/smoke/CLAUDE.md
.github/                 repository automation
  workflows/             tag-triggered release
    release.yml          on a v* tag: lint, unit and install tests, then four-target build and GitHub release
LICENSE                  MIT
README.md                public install, human login, validation matrix, release preparation
THIRD_PARTY_NOTICES.md    browser dependency notices; complete release notices collected from vendor and Go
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

## Committed data

- Use synthetic workspace data in committed examples, tests, and work records. Keep private Slack content, workplace identifiers, credentials, and private archive measurements outside Git.

## Go rules

Use the documented library when its capability is needed. Do not substitute an
alternative because the use case feels small. Do not add capabilities the
application does not need.

- Module `github.com/AndreiD108/slack-cli`, Go 1.26, vendored deps (`-mod=vendor`). Run `go mod tidy && go mod vendor` when dependencies change.
- Use `go doc <package-or-symbol>` for package APIs and the `LSP` tool (gopls) for definitions, references, types, symbols, implementations, and call hierarchies.
- Do not read entire dependency source trees unless `go doc`, package documentation, or gopls is insufficient.
- Before commits: `golangci-lint fmt --diff ./... ; golangci-lint fmt ./... && golangci-lint run ./...` (`make lint` checks without writing).
- Run unit tests with `gotestsum --format pkgname-and-test-fails ./...`; use the additional lanes in the Testing contract.
- Structure:
  - `cmd/<entrypoint>/main.go` contains the entrypoint; `setup.go` wires dependencies. Application packages must not import the entrypoint.
  - Application packages live under `internal/`; root-level non-Go directories hold operational assets.
  - Command groups live in `internal/cli/<group>/` subpackages and use `internal/cli/command` helpers; the root `cli` package registers them.
  - Root map keeps one line per package under `internal/`; a package gets its own child map once it passes about 15 rows.
- Stack for this application:
  - CLI: `github.com/spf13/cobra` and `github.com/spf13/pflag`.
  - HTTP and JSON: standard library; Slack transport belongs to `internal/slackapi`.
  - Logging: standard-library `log/slog`.
  - Terminal input: `golang.org/x/term`. Human selection prompts: `charm.land/huh/v2` with `charm.land/lipgloss/v2`; plain text except one accent on the selected option.
  - PostgreSQL vector addon: `github.com/jackc/pgx/v5` and `github.com/jackc/pgx/v5/pgxpool`.
  - Crypto: standard-library AES-GCM and `golang.org/x/crypto` Argon2id/HKDF.
  - Testing: `net/http/httptest`, `github.com/stretchr/testify`, `github.com/testcontainers/testcontainers-go`, and gotestsum. Use `github.com/creack/pty` for interactive smoke capture; reuse `internal/fakeslack` for Slack fixtures.
  - Linting: golangci-lint v2; disable the default set and enable linters explicitly.
    - Enable errcheck, govet, ineffassign, staticcheck, unused, errorlint, bodyclose, noctx, testifylint, and revive.
    - Enable only the exported rule in revive.
    - Format with gofumpt and goimports.
    - Exclude `(io.Closer).Close` from errcheck.
- SQL/database policy: use handwritten queries in the owning store or repository package. Use pgx for the vector addon. Do not introduce sqlc, sqlx, or an ORM unless explicitly requested.
- Keep the implementation self-contained and reuse this repository's shared seams.

## Agent output contract

- Finite command: one JSON document on stdout, `{"schema":"slack-cli/v1","kind":<kind>,...payload}`, written only on success. Declare with `command.Finite`. Payload fields never use `schema` or `kind`; the document writer fails on them at run time.
- Stream command: NDJSON on stdout, one `{"kind":...}` object per line, flushed. Declare with `command.Stream`.
- Failure: stdout empty (a stream keeps its records so far), one `{"error":{"class","message","next_step","details"?}}` line on stderr. `failure.New` panics on an empty next step; next_step names the command or action that resolves it.
- Reads answer from the local store only, never Slack, and never wait for sync. A reply carries `freshness` (an array of
  `wire.Freshness`) only when a scope it reads is hydrating (history not yet fetched to the effective floor, first listing
  of a directory or resource not done, thread replies pending) or sync is off for the login; otherwise the field is omitted.
  Sync off replaces every other block with one `scope: login`, `state: stale`, `reason` sync_disabled|login_expired,
  `newest_ts` block. Reads of an expired login succeed (`session.Manager.ReadRoute`); mutations, watch, and sync still
  refuse it. Fields, pinned by `wire/content_test.go`: `scope`, `conversation`, `count` (search and messages list: a
  block summarizing `count` hydrating conversations without a result), `thread_ts`, `state` (hydrating|stale), `reason`,
  `oldest_ts`, `newest_ts`, `replies_pending`. Build blocks in `internal/reads` (`Reader.Present`); agent-facing meanings
  live in `command.ReadsHelp`. Search is `degraded` only for hydrating or sync-off scopes (or an addon footer).
- List pages carry `next_cursor`: an opaque `wire.Cursor` (base64url JSON: command, scope, boundary ts, direction),
  refused as usage by any other command or scope.
- Exit codes are stable: internal=1 usage=2 auth=3 consent=4 not_found=5 conflict=6 remote=7 daemon=8 canceled=130.
- `--format json|prose` is global, default json; a command opts into prose with `output.ProseAnnotation`, others reject it as usage.
- Mutations, `auth remove`, `inbox webhook set`, and `sync enable` (code only with `--purge`, checked before settings change) register
  `--consent-code` via `command.RequireConsent`; every other command rejects the flag.
  Ordinary `drafts create/edit/delete` need no consent: no publication, scheduling, or file sharing. They still use durable attempts.
  Draft edit/delete accept an optional code through separate consented routes; scheduled targets require it. Send/schedule always require it.
  Consented routes check the code (a missing one included) before reading the body.
- Mutations go through `internal/mutate` and carry an attempt id (`--attempt-id`, default fresh); a reused id replays the
  recorded outcome. Failures carry `details.attempt_id` and `attempt_state` (failed|uncertain|unknown); uncertain and
  unknown name `attempts get <id>` and forbid a blind rerun. A read-back that contradicts the write is `conflict` with
  `details.observed`.
- `--login <name>` is global (`command.Login`); without it the active login applies. Login-scoped daemon calls send it as `X-Slack-CLI-Login` (`client.Call.Login`).
- Help is plain text, exit 0, and never authenticates, reads settings, probes providers, starts the daemon, writes helpers, creates state, or touches the network. `cli.Dependencies` fields must be functions called only inside command bodies; the help audit fails otherwise.
- Agent output has no color, spinners, progress bars, cursor rewriting, tables, or decorative prose. Human authentication prompts may use keyboard selection and terminal colors; keep those out of agent output, help, and redirected output.
- Leaf help is the authoritative signature source; `skills/slack-cli/SKILL.md` is the map. A change to a command,
  flag, reply field, error class, or freshness state the skill names updates the skill in the same change.

## Local change journal

- Message/reaction transitions commit with archive writes and remain until a workspace purge, or an age purge
  (`sync enable --purge`) deletes their message; `journal_scopes` keeps positions and recording times monotonic past it. The journal is separate from search work, watch delivery, and unsent drafts.
- Creation means first observed in this archive, including hydration. Recorded time is local observation time, not Slack creation time. References resolve to current stored content; outages and unobserved intermediate edits are not reconstructed.

- `internal/inbox` owns subscription table SQL; `internal/store` owns journal SQL. Both use the same `TeamTx` snapshot.
- Named inboxes bind to team/user and journal epoch, not login name. Management is local; only webhook set requires consent. Queue state is authoritative for retained observations, not Slack completeness.
- Create/reset resolve starts in the registration transaction. Position cursors are reusable within one identity, never acknowledgement tokens. Reset and recreation replace the persistent generation; updates preserve it.

- One pending batch freezes event membership and its examined range. Read never acknowledges; ack clears the batch, not journal rows. Counts combine frozen members with current-selection work after that range.
- Delivery mode changes preserve the pending batch ID and members but replace acknowledgement authority. CLI read/ack refuse webhook mode. `reads.JournalEvents` supplies current content and conversation coverage, not historical bodies.

- Webhook set approves one destination/authentication through pinned consent; background delivery never forwards consent or Slack credentials. Local workers run with sync off and expired Slack credentials, but drain on removal, purge and shutdown.

## Daemon IPC contract

- HTTP/1.1 over the Unix socket from `config.Resolve`; no TCP, no auto-start, and no CLI fallback to Slack or the database when the daemon is absent.
- Every request carries `X-Slack-CLI-Protocol: <ipc.Protocol>`; any other value gets 426. Bump `ipc.Protocol` on any incompatible route or wire change, in the same commit, and note it here. Current: 39 (`contains` query parameter on messages history and list).
- Non-2xx replies are `wire.ErrorEnvelope`, the stderr failure shape; the client returns the daemon's class unchanged. Transport and protocol problems become class `daemon` with `config.StartStep()` or `config.RestartStep()`.
- New endpoints: types in `internal/ipc/wire`, handlers in `internal/daemon/httpapi`, client calls through `client.Do` or `client.Stream`. Long-lived routes wrap in `httpapi.Streaming` so shutdown ends them; mutation routes wrap in `consent.Require`, except the isolated ordinary-draft wrapper in `httpapi/drafts.go`.
- Paths come only from `internal/config`; `slack-cli paths` (hidden) prints them for scripts, and `slack-cli health` (hidden) prints the running daemon's health. The install script uses both, pins the resolved paths into the service unit, and records them in `~/.local/lib/slack-cli/paths.json` for uninstall.

## Slack HTTP contract

- Every Slack call goes through `internal/slackapi`: POST form to `https://<workspace>.slack.com/api/<method>` with `token=<xoxc>` and `Cookie: d=<URL-encoded xoxd>`. Slack answers `invalid_auth` to an unencoded `d`; `Session.XOXD` holds the decoded value.
- One `slackapi.Client` per login; its pace clock (1.25 s) and 429 push are shared by every caller of that login. A second client for the same login splits the budget.
- Declare each method `slackapi.Read` or `slackapi.Mutation`. Mutations are sent once: `AmbiguousError` means the write may have landed, so check Slack before retrying; `TransportError` from a mutation means it was never sent.
- `errors.Is(err, slackapi.ErrSessionInvalid)` marks a dead login. Error strings and package logs are redacted; never log or quote a reply body.
- Integration tests run against `fakeslack.New(xoxc, xoxd)` with `Options.BaseURL`; add fixtures under `internal/fakeslack/testdata/` with invented ids and text.

## Testing contract

- unit: `make test` (`gotestsum --format pkgname-and-test-fails ./...`). Go toolchain only, offline.
- install: `make test-install` (bash). Temp HOME, stubbed `go`, `systemctl`, `launchctl`, and `uname`; touches no real service.
- integration: `make test-integration` (build tag `integration`). Local fake HTTP/websocket servers only; live Slack forbidden. Vector tests run a pgvector container through `vector/pgtest`, which needs Docker or rootless podman (`systemctl --user start podman.socket`).
- smoke: `make test-smoke` (build tag `smoke`). Live `SmokeWorkspace` only, through `test/smoke/harness` (lane rules in `test/smoke/CLAUDE.md`); credentials come from `~/.config/slack-cli-smoke/env`, outside the repo and never committed. A missing capability is a visible failure or explicit unsupported result, never a skip.
- A test that runs `daemon.Run` sets `SLACK_CLI_SOCKET`, `SLACK_CLI_CONFIG_DIR`, and `SLACK_CLI_DATA_DIR` to temp dirs; otherwise it opens the developer's real archive and registry.

## Install and release

- After finishing work, reinstall the checkout so the running daemon matches it: `bash scripts/install/install.sh --source`
  (builds, replaces the binary, restarts the user service). Source installs refuse `slack-cli update`.
- Releases: pushing a `v*` tag runs `.github/workflows/release.yml` (lint, unit and install tests, then
  `scripts/release/build.sh` and a GitHub release; a `-` suffix makes a prerelease). Release installs update with `slack-cli update`.
