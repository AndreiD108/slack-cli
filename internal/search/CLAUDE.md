# search

The search subsystem: chunking messages, keeping the chunk index current from the store's
`pending_changes` queue, and (later) the query pipeline and vector addon. See `../../CLAUDE.md` for the
wider system.

## Scope

Everything under `internal/search/`. Child map: `chunker/CLAUDE.md`.

## File tree

Use this tree as a map — scan it to find the parts your task touches, then go straight there.

<!-- BEGIN FILE TREE -->
```
chunker/               messages → chunks, pure: thread/timeline rules, splitter, o200k tokens, BLAKE3 — see chunker/CLAUDE.md
index/                 sole pending_changes consumer: chunk tables, FTS per tier, embed backlog
  helpers_test.go      store fixture, chunk/backlog snapshots, rebuild oracle, coverage + FTS consistency checks
  index.go             Indexer: Run (version check, drain on signal, retry), Drain, plan, apply (ack in write tx), affected
  index_integration_test.go  (integration) Run woken by commits: edits, replies, deletes, join → joined FTS, leave → back
  index_test.go        metadata, one-thread edit, deletes, parent leaving timeline, 999-row page, replay, tiers, rebuild
  load.go              read + render a conversation's messages (names, files, bot authors), thread/timeline queries
  oracle_test.go       random inserts/replies/edits/deletes/renames, tiny pages; each drain equals a full rebuild
  query.go             Pending (queued changes, or chunks naming a queued user), Lexical (filtered bm25 per tier)
  query_test.go        Lexical filters, tiers, limit, query syntax as plain text; Pending per team
  timeline.go          windows: seeds a timeline change can reach plus their context; window chunks
  users.go             user changes → one pass per conversation naming them (chunk_users); last acks, others fence
  users_test.go        rename re-renders text + FTS, adds only changed chunks, no-op user, pending, purge fence
  version.go           CheckVersions: other/missing chunker version → drop, rebuild rows, one reset, record version
  write.go             replace a chunk set (ids kept, members + named users, add/remove backlog), moveTier, noteVersion
```
<!-- END FILE TREE -->

## Layout rules

- Subpackages never import the parent `search` package (pipeline, task 016); if the pipeline needs to be
  imported by `index`, it goes in `search/query/` instead.
- `index/` gets its own map once it passes about 15 rows.
