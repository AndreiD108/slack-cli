# cli

The command tree: root flags, output modes, command groups, and the mapping from outcome to exit code. The
agent output contract it enforces is in `../../CLAUDE.md`.

## Scope

Everything under `internal/cli/`. No nested CLAUDE.md.

## File tree

Use this tree as a map — scan it to find the parts your task touches, then go straight there.

<!-- BEGIN FILE TREE -->
```
auth/                         human login/reset-consent; agent list, status, use and consented remove
  auth.go                     Deps, NewGroup, daemon reload result after registry writes
  export_test.go              test hook: consent failure delay
  helpers_test.go             CLI env over a temp registry, run/doc/failure decoders, login seeding
  login.go                    browser-or-cookie prompt, --browser/--history-days, isolated smoke preset and identity result
  readiness.go                one bounded sync snapshot after reload; health, identity and archive readiness kept distinct
  readiness_test.go           readiness classification: idle alone is insufficient, feed/reconciliation/error gates
  readiness_integration_test.go  successful login survives unavailable readiness; one status request and progress command
  reset.go                    human-only reset-consent, selected login, reload and old-code authority warning
  reset_test.go               hidden reset, unchanged generation, mismatch/empty/cancel rollback and terminal requirement
  login_integration_test.go   (integration) smoke login over fakeslack reaches a running daemon; re-login; remove
  manage.go                   list, status, use, remove (consent under the registry lock), remove --purge-workspace
  manage_test.go              documents, login selection, consent on remove, reads reject the code, smoke rules
  purge_integration_test.go   (integration) second user blocked, purge through the daemon frees and rebinds the team
  purge_test.go               --purge-workspace refuses a consent code, needs the daemon, keeps the login
  select.go                   Charm huh keyboard selector, terminal-only output, context and user cancellation
  select_linux_test.go        PTY arrow/Enter routing, terminal restoration, cancellation and redirected-output refusal
  terminal.go                 NewTerminal: echo off/on in the caller (termios), line read in background, cancelable
  terminal_linux_test.go      PTY: line read, echo restored after cancel before and during the read
  termios_darwin.go           termios ioctl constants (macOS)
  termios_linux.go            termios ioctl constants (Linux)
content/                      conversations, members, messages, threads, reactions, attempts: reads (GETs) and consented writes
  attempts.go                 attempts get: one write attempt and its recorded outcome
  content.go                  Deps, NewGroups, tri-state flags
  webhook_integration_test.go  (integration) consented destination, secret-free status and delivery with Slack sync off
  inbox_integration_test.go   (integration) inbox lifecycle, exact counts, starts, local edits and cross-login fences
  content_integration_test.go (integration) every leaf through a real daemon over fakeslack; expired login → auth login
  content_test.go             usage and daemon-absent failures per leaf, help names which fields feed which commands
  conversations.go            conversations list (filters, cursor), get, resolve, monitoring on|off|auto (local, no consent)
  conversations_write.go      conversations open (--member, DM/group DM), join, leave
  helpers_test.go             CLI env over a temp registry, run and failure helpers
  members.go                  members list (filters, cursor), get, resolve
  enumerate.go                messages list: exact archive enumeration, author/type/date/current-membership/--contains filters
  enumerate_integration_test.go  (integration) multi-page enumeration and --contains, monitoring inclusion, intersected filters, cursor fencing
  messages.go                 messages history (--since/--until/--replies/--contains), messages get, messages around, threads replies
  messages_write.go           messages send, reply (--broadcast, --file/--file-title), edit, delete
  mutations_integration_test.go  (integration) every write through a real daemon: consent refusal, replay, restart sweep
  reference.go                shared read URL signature normalization and help
  reference_test.go           URL signature refusals before the daemon; valid forms reach transport
  reference_integration_test.go  (integration) URL/ID equivalence, active/explicit login fences, no remote reads
  reactions.go                reactions add/remove <conversation> <ts> <name>
  writes.go                   content write help (local_pending), --text/--blocks reader, --file/--file-title, upload wait
  writes_test.go              flag failures before the daemon, --blocks shape, dropped connection names the attempt, help
command/                      helpers shared by root and group packages
  command.go                  Finite (Kinded overrides kind)/Stream/Service/Human modes, --login, Group, Report, UsageError
  consent.go                  RequireConsent for mutations and login removal; reads reject --consent-code; FlagError names --full's reads
  full.go                     AcceptFull: --full on messages history/get and threads replies (full stored record); FullHelp
  io.go                       daemon GET/POST helpers: Get/Fetch, Post (local setting), Write (unanswered → attempts get), WriteFlags, ListFlags, help
  prose.go                    FiniteProse: finite command that also renders --format prose from the same payload
  reload.go                   Reload/DaemonReload: daemon reload after a registry write, reported never failed
  time.go                     ParseTime: --since/--until as Slack ts, unix seconds, RFC 3339, or date → 6-digit ts
  time_test.go                ParseTime accepted forms (end of day for --until) and rejected values
daemon.go                     `daemon` command: foreground service loop
drafts/                       local draft reads, ordinary writes without consent, consented native publication and scheduling
  drafts.go                   list/get/create/edit/delete, expected version, private files and scheduled consent help
  input.go                    native blocks file/stdin, text replacement, private file paths and upload wait
  schedule.go                 consented native schedule/reschedule, explicit RFC 3339 instant
  send.go                     consented native send-now, confirmed message and cleanup_pending help
  send_integration_test.go    publication, consent refusal, local message and durable replay across daemon restart
  drafts_test.go              usage before daemon, native blocks, files with broadcast
  helpers_test.go             isolated registry and CLI fixtures
  daemon_integration_test.go  real daemon on isolated paths over fake Slack
  drafts_integration_test.go  no-consent lifecycle, private files, replay, local reads, scheduled refusal, expiry
drafts_help_test.go           narrow consent exception and attempt flags
files/                        `files` group: download a stored message's file to a path (no consent)
  files.go                    NewGroup, files download <id> --out (absolute path sent; 30 min wait), reply fields
  files_integration_test.go   (integration) send --file then download through a real daemon: consent, cap, conflict, bytes
  files_test.go               failures before the daemon (--out, --file with --blocks/--broadcast, titles), help text
  helpers_test.go             CLI env over a temp registry, run and failure helpers, login seeding
inbox/                        named local journal subscriptions and consented webhook destination setup
  inbox.go                    create/list/get/update/reset/delete, starts, event selection and local-history help
  webhook.go                  set/remove/pause/resume, bearer file input, batching and receiver protocol help
  consume.go                  read/ack, bounded batches, one acknowledgement cursor and current-state help
  inbox_test.go               invalid input before transport; all management commands require the daemon
health.go                     hidden `health` document: running daemon's version, protocol, uptime, vector (install script)
health_test.go                health document over a fake socket; absent daemon is daemon class
help.go                       help rendering with terminal escapes stripped
help_audit_test.go            every command's help is inert; output mode, Human only under auth, consent flag audit
paths.go                      hidden `paths` document: socket, data, config dirs for scripts
update.go                     `update`: run the installer kept beside the binary; refuses source and uninstalled copies
update_test.go                fake installer layouts: linked binary, already latest, source refusal, installer error
vacuum.go                     hidden `vacuum` document: archive rebuild with the daemon stopped (store.Vacuum); refusals by class
vacuum_test.go                not_found without an archive, daemon-class while locked, document shape, --consent-code refused
paths_test.go                 paths document and resolution failure
personal/                     `saved`, `reminders`, `read`, `sections` groups: Later items, read markers, sidebar (local reads, consented writes)
  helpers_test.go             CLI env over a temp registry, run and failure helpers, login seeding
  personal.go                 NewGroups, Deps, shared write help, item/section field docs, ts padding, RFC 3339 or Unix time flags
  personal_integration_test.go  (integration) every leaf through a real daemon over fakeslack: consent refusal, read-backs, built-in refusal
  personal_test.go            failures before the daemon (ts, times, --state, --after, flag combos), help fields
  read.go                     read mark|unmark|mark-thread|unmark-thread (--ts; default newest stored message)
  reminders.go                reminders list (due items), add (--text or message), complete/delete by Later id
  saved.go                    saved list (--state, --conversation, paging), add (--due), complete, remove by conversation + ts
  sections.go                 sections list, create, rename, delete, move --after, add/remove conversations
root.go                       NewRoot, Execute, Dependencies, Options, --login, root help text
root_test.go                  contract tests: documents, streams, usage errors, panics, daemon
search/                       `search`: keyword (+ semantic, with the vector addon) search over the archive; JSON envelope or --format prose
  monitoring_integration_test.go  (integration) bot-card channel classifies monitoring; default excludes, --monitoring finds; override off/auto
  prose.go                    prose rendering of the envelope: conversation/week/day/unit, > matched · padding, footer lines (status, tiers, semantic)
  prose_test.go               byte-exact prose for results with padding and files, and for no_match
  restart_integration_test.go (integration) daemon restart over fakeslack: startup gap reconciled, search ok, no footer, gaps, or freshness
  search.go                   NewCommand, filters, --include-unjoined, --monitoring, --limit, --mode, --sort, --all, agent help (retrieval, scope, footers)
  search_integration_test.go  (integration) real daemon over fakeslack: scope, unjoined, thread unit, no_match, prose, --mode/--sort/--all, sync off
  status_integration_test.go  (integration) degraded only while history is held; ok with no freshness during an open reconcile
  search_test.go              usage failures before the daemon; valid flag sets reach the (absent) daemon
sync/                         `sync` group: enable (--unjoined-rescan, history days, unjoined override, --purge), disable, status (--format prose, --pretty)
  helpers_test.go             CLI env over a temp registry, run/doc/failure decoders, login seeding
  pretty.go                   --pretty: a block per login for `watch`, a row per tier with ETA, messages per minute; local clock
  purge.go                    enable --purge: consent checked before settings change, reload required, POST purge (40 s)
  purge_integration_test.go   (integration) age purge: counts, thread kept, watch closed, repeat; mid-crawl window, inbox, feed, resume
  purge_test.go               consent/usage refusals change nothing, no daemon keeps settings, running reply names sync status
  pretty_test.go              byte-exact block: mid-crawl, repair owed, frozen, idle with next rescan, due, expired, starting; span
  prose.go                    prose rendering of sync status: a paragraph per login, a sentence per line (state, feed, tiers, messages, error)
  prose_test.go               byte-exact prose for a syncing, a disabled, and a blocked login; no login
  sync.go                     NewGroup, enable --unjoined-rescan/--history-days, sync_setting and sync_status (FiniteProse, --pretty wrapper) documents
  sync_integration_test.go    (integration) real daemon over a fakeslack workspace: idle status, tiers, disable
  sync_test.go                enable/disable without daemon (note), failures: unknown login, consent flag, prose, --pretty misuse, daemon
version.go                    `version` document
watch/                        `watch`: NDJSON stream of live changes from the daemon (filters, end records → exit class)
  helpers_test.go             CLI env over a temp registry, run/failure helpers, login seeding
  watch.go                    NewCommand, agent help (filters, record kinds), forward records, end record → failure
  watch_integration_test.go   (integration) fast/slow/thread watchers over a fake feed, overflow gap, drop, disable, expiry, shutdown, cancel
  watch_test.go               usage failures before the daemon, absent daemon, query round trip
```
<!-- END FILE TREE -->

## Registry writes report the daemon, never fail on it

`auth` commands that write the registry then call `POST /v1/reload` and put the outcome in a `daemon` field.
An absent or broken daemon is reported there with its next step; the write itself has already succeeded.
