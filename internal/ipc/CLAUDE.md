# ipc

The CLI↔daemon transport: the Unix socket and protocol header, the CLI-side client, and `wire`, every type that
crosses the socket. The rules are in the Daemon IPC contract of `../../CLAUDE.md`.

## Scope

Everything under `internal/ipc/`. No nested CLAUDE.md.

## File tree

Use this tree as a map — scan it to find the parts your task touches, then go straight there.

<!-- BEGIN FILE TREE -->
```
ipc.go               Protocol constant + header, Listen (private dir, lock, stale socket), Dial
ipc_test.go          permissions, stale replacement, live/locked/non-socket/shared-dir refusals
client/              CLI side: Do (30 s or Call.Timeout), Stream (NDJSON, no timeout), Health, Reload
  client.go          requests, headers, reply decoding, NDJSON line reader
  client_test.go     absent daemon, mismatch, pass-through, malformed replies, timeout, streams
  errors.go          transport/reply failures → daemon class with start/restart next step; ErrUnanswered (maybe delivered)
wire/                every type that crosses the socket; one file per endpoint group
  daemon.go          health and reload paths and replies (health vector block), login header
  webhook.go         webhook configuration, secret-free status and versioned receiver batch
  inbox.go           management/read/ack routes, retained events, batch tokens, queue state and reusable positions
  drafts.go          local draft reads, version-bound writes, consented send/schedule routes and distinct publication states
  error.go           error envelope, class → HTTP status, WriteJSON/WriteError
  files.go           files download path, FileDownloaded reply, UploadAllowance (CLI and daemon wait for uploads)
  content_test.go    pinned cursor and freshness JSON, omitted empty freshness, foreign cursors refused, query round trips and rejections
  conversations.go   conversation read paths + monitoring override path, ConversationsQuery, Conversation (monitoring fields), replies
  enumerate.go       messages list route, author/type/membership/date query encoding and validation
  enumerate_test.go  enumeration query round trip, defaults, invalid filters and bounds
  cursor.go          Cursor: base64url JSON boundary bound to one command and scope; DecodeCursor
  freshness.go       Freshness block (hydrating or sync-off login; fields pinned), scope, state, reason names
  members.go         member read paths, MembersQuery, Member, list/get/resolve replies
  messages.go        history (+replies)/get/replies/around paths and queries, AroundReply, Message (anchor, mentions, links, files, reactions), cursor commands
  mutations.go       write paths, op names, request/reply types, Attempt; attempt_id/attempt_state detail keys
  personal.go        saved/reminders/sections paths, SavedQuery, SavedItem, Section, write requests/replies, op names
  reference.go       read URL workspace/team query encoding and decoding
  query.go           limits and defaults, tri-state booleans, usage failures for bad query values
  search.go          search route, SearchQuery (filters, --limit, --sort, Monitoring), envelope: tiers, results, footers (+ reason), freshness
  search_test.go     query round trip and rejects, envelope field names pinned
  smoke.go           smoke raw call body (method, params), feed drop and frames replies
  vector.go          vector addon health: states, semantic_unavailable reasons, catching_up, VectorHealth
  sync.go            sync status path and reply: per-login state, tiers (repair when owed, unjoined rescans), feed, messages, last error
  watch.go           watch path, WatchQuery (conversations, conversation:thread_ts, kinds), stream records, gap/closed reasons
  workspaces.go      workspace purge path, request, reply (deleted rows per table)
```
<!-- END FILE TREE -->

## Wire conventions

- Read routes are GETs; each query type has a `Values()` encoder and a `Parse*` decoder that turns bad values into
  usage failures, so the CLI and daemon never hand-build query strings.
- Booleans that filter are `*bool`: nil does not filter.
- A `Cursor` names its command and scope; `DecodeCursor` refuses one from another command or scope.
