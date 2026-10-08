# slack-cli

Agent-facing Slack CLI (`slack-cli`): one Go binary that is both the client commands and a long-running
daemon that owns the Slack connection, a local SQLite archive, and search. Agents are the only readers
of command output; humans only authenticate and manage the daemon.

## Scope

Overview of the whole repository. No child CLAUDE.md files yet.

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
  cli/                   command tree, global flags, outcome → exit code
    command/             helpers shared by root and group packages
      command.go         Finite/Stream/Service output modes, Group, Report, UsageError
      consent.go         RequireConsent for mutations; reads reject --consent-code
    daemon.go            `daemon` command: foreground service loop
    help.go              help rendering with terminal escapes stripped
    help_audit_test.go   every command's help is inert; output mode + consent flag audit
    root.go              NewRoot, Execute, Dependencies, Options, root help text
    root_test.go         contract tests: documents, streams, usage errors, panics, daemon
    version.go           `version` document
  daemon/                long-running process; Run(ctx) stub until IPC lands
    daemon.go            Run blocks until context cancel
    daemon_test.go       Run returns on cancel
  failure/               structured error, classes, exit codes, stderr writer
    failure.go           Error, New (non-empty next step), From, Write
    failure_test.go      pinned exit codes, stderr shape, conversion rules
  output/                stdout contracts
    format.go            --format json|prose flag, ProseAnnotation
    output.go            WriteDocument: buffered {"schema","kind",...} document
    output_test.go       byte-exact document/stream shapes, flush per line
    stream.go            StreamWriter: flushed NDJSON {"kind",...} records
.golangci.yaml           golangci-lint v2: explicit linter set, gofumpt + goimports
Makefile                 build (ldflags version), test lanes, lint, fmt, vet
tools.go                 build-tag import pins for vendored deps
```
<!-- END FILE TREE -->

## Discipline

- Source code files cap at ~500 lines (tests included). Split by concern if crossing.
- Above rule applies even to files you have not authored yourself. If you touch it, you fix it.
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
- Mutations register `--consent-code` via `command.RequireConsent`; every other command rejects the flag.
- Help is plain text, exit 0, and never authenticates, starts the daemon, creates state, or touches the network. `cli.Dependencies` fields must be functions called only inside command bodies; the help audit fails otherwise.
- No color, spinners, tables, or decorative prose; human text only in the `auth` group.

## Testing contract

- unit: `make test` (`gotestsum --format pkgname-and-test-fails ./...`). Go toolchain only, offline.
- integration: `make test-integration` (build tag `integration`). Local fake HTTP/websocket servers only; live Slack forbidden.
- smoke: `make test-smoke` (build tag `smoke`). Live `SmokeWorkspace` only, through the harness; credentials come from `~/.config/slack-cli-smoke/env`, outside the repo and never committed. A missing capability is a visible failure or explicit unsupported result, never a skip.
