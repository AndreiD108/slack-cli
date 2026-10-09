# slack-cli

Agent-facing Slack CLI (`slack-cli`): one Go binary that is both the client commands and a long-running
daemon that owns the Slack connection, a local SQLite archive, and search. Agents are the only readers
of command output; humans only authenticate and manage the daemon.

## Scope

Overview of the whole repository except subtrees with their own CLAUDE.md. Child CLAUDE.md files:
`internal/auth/CLAUDE.md`, `internal/cli/CLAUDE.md`, `internal/slackapi/CLAUDE.md`, `internal/store/CLAUDE.md`,
`test/smoke/CLAUDE.md`.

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
  auth/                  encrypted login registry and `auth login` ceremony — see internal/auth/CLAUDE.md
  cli/                   command tree, global flags, output modes, `auth` group — see internal/cli/CLAUDE.md
  config/                path resolution, smoke-root detection, daemon start/restart next steps
    paths.go             socket/data/config resolution: SLACK_CLI_* → XDG → platform default; sun_path cap
    paths_test.go        resolution table per platform, rejected values
    service.go           StartStep/RestartStep next-step text for an absent or stale daemon
    smoke.go             smoke env names, SmokeRoot: SLACK_CLI_SMOKE=1 + config override + .smoke-root marker
    smoke_test.go        smoke root accepted only with all three conditions
  consent/               consent seam for mutation routes
    consent.go           Verifier interface, X-Consent-Code, Require middleware (before body read)
    consent_test.go      missing, wrong, verified code
  coverage/              coverage and gaps tables: states, membership transitions, gap open/close (caller's tx)
    coverage.go          State, Row, Ensure, OnMembership (hydrating / stale / partial left_private), Get
    coverage_test.go     missing row, gap close keeps the first close time
    gaps.go              OpenGap, CloseGap
  daemon/                long-running process
    daemon.go            Run: paths, listen, open store, load sessions, routes (smoke only on a smoke root), serve
    daemon_test.go       Run lifecycle on temp socket/data/config dirs; smoke routes gated by the smoke root
    integration_test.go  (integration) health/reload via client, flush per NDJSON line, shutdown drain
    server.go            Serve: http.Server on the listener; streams end at shutdown, finite requests drain
    httpapi/             routes and middleware; route types live in ipc/wire
      daemon.go          Lifecycle: GET /v1/health, POST /v1/reload
      httpapi_test.go    protocol 426, health, reload, JSON 404, panic, streaming stop, NDJSON flush
      middleware.go      Handler: panic recovery, protocol check, JSON 404 for unknown endpoints
      smoke.go           SmokeRoutes: GET /v1/smoke/bootstrap, raw auth.test + every conversations/users page
      smoke_integration_test.go  (integration) bootstrap over fakeslack returns every raw page
      stream.go          Streaming wrapper (ends on shutdown), NDJSON flushed writer
      workspaces.go      POST /v1/workspaces/purge: delete a login's workspace archive (local, no consent)
  fakeslack/             fake Slack HTTP server for integration tests (any package)
    fakeslack.go         session auth check, fixtures/scripted replies, faults: 429, reset, 5xx, Slack error, Set-Cookie
    fakeslack_test.go    auth mirrors Slack (encoded d only); fixtures valid and synthetic
    fixtures.go          Fixture loader for testdata/; ServeFixtures wires every wrapper's method
    testdata/            synthetic Slack replies per method, paged where Slack pages (ids, names, text invented)
    webpage.go           GET /ssb/redirect: boot page with api_token/team_id for the right d, else 302
  failure/               structured error, classes, exit codes, stderr writer
    failure.go           Error, New (non-empty next step), From, Write
    failure_test.go      pinned exit codes, stderr shape, conversion rules
  ipc/                   CLI↔daemon transport over the Unix socket
    ipc.go               Protocol constant + header, Listen (private dir, lock, stale socket), Dial
    ipc_test.go          permissions, stale replacement, live/locked/non-socket/shared-dir refusals
    client/              CLI side: Do (30 s), Stream (NDJSON, no timeout), Health, Reload
      client.go          requests, headers, reply decoding, NDJSON line reader
      client_test.go     absent daemon, mismatch, pass-through, malformed replies, timeout, streams
      errors.go          transport/reply failures → daemon class with start/restart next step
    wire/                every type that crosses the socket; one file per endpoint group
      daemon.go          health and reload paths and replies, login header
      error.go           error envelope, class → HTTP status, WriteJSON/WriteError
      smoke.go           smoke bootstrap path and reply (raw Slack pages)
      workspaces.go      workspace purge path, request, reply (deleted rows per table)
  output/                stdout contracts
    format.go            --format json|prose flag, ProseAnnotation
    output.go            WriteDocument: buffered {"schema","kind",...} document
    output_test.go       byte-exact document/stream shapes, flush per line
    stream.go            StreamWriter: flushed NDJSON {"kind",...} records
  session/               daemon's per-login runtimes: credentials, client, services, expiry, archive binding
    archive.go           bind each login to its team at reload (another user's archive blocks it), PurgeWorkspace
    archive_test.go      second user blocked until purge, re-login moves the write scope, purge restarts services
    expiry_integration_test.go  (integration) invalid_auth from fakeslack expires login, Route answers auth
    http.go              LoginOf header, consent Verify (1 s failure delay), Route for login-scoped endpoints
    runtime.go           Runtime: Credentials, client, Scope, service start/halt (no overlap), expiry/blocked stop services
    runtime_test.go      interleavings: expiry before start, stale rejection, slow workers, Close waits
    session.go           Manager: Register services, Reload from registry, expire (one place), Login, Close
    session_test.go      lifecycle: enable/disable/expire/re-login/remove/close, stale rejection, Verify
  slackapi/              daemon's Slack HTTP client: pacing, retry, redaction — see internal/slackapi/CLAUDE.md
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

- Finite command: one JSON document on stdout, `{"schema":"slack-cli/v1","kind":<kind>,...payload}`, written only on success. Declare with `command.Finite`.
- Stream command: NDJSON on stdout, one `{"kind":...}` object per line, flushed. Declare with `command.Stream`.
- Failure: stdout empty (a stream keeps its records so far), one `{"error":{"class","message","next_step","details"?}}` line on stderr. `failure.New` panics on an empty next step; next_step names the command or action that resolves it.
- Exit codes are stable: internal=1 usage=2 auth=3 consent=4 not_found=5 conflict=6 remote=7 daemon=8 canceled=130.
- `--format json|prose` is global, default json; a command opts into prose with `output.ProseAnnotation`, others reject it as usage.
- Mutations and `auth remove` register `--consent-code` via `command.RequireConsent`; every other command rejects the flag.
- `--login <name>` is global (`command.Login`); without it the active login applies. Login-scoped daemon calls send it as `X-Slack-CLI-Login` (`client.Call.Login`).
- Help is plain text, exit 0, and never authenticates, starts the daemon, creates state, or touches the network. `cli.Dependencies` fields must be functions called only inside command bodies; the help audit fails otherwise.
- No color, spinners, tables, or decorative prose; human text only in the `auth` group.

## Daemon IPC contract

- HTTP/1.1 over the Unix socket from `config.Resolve`; no TCP, no auto-start, and no CLI fallback to Slack or the database when the daemon is absent.
- Every request carries `X-Slack-CLI-Protocol: <ipc.Protocol>`; any other value gets 426. Bump `ipc.Protocol` on any incompatible route or wire change, in the same commit, and note it here. Current: 3 (workspace purge route).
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
