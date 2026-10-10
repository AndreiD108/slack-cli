# search

The search subsystem: chunking messages, keeping the chunk index current from the store's
`pending_changes` queue, the query pipeline that answers `slack-cli search`, and the optional vector addon
that adds a semantic leg. See `../../CLAUDE.md` for the wider system.

## Scope

Everything under `internal/search/`. Child maps: `chunker/CLAUDE.md`, `vector/CLAUDE.md`.

## File tree

Use this tree as a map — scan it to find the parts your task touches, then go straight there.

<!-- BEGIN FILE TREE -->
```
chunker/               messages → chunks, pure: thread/timeline rules, splitter, o200k tokens, BLAKE3 — see chunker/CLAUDE.md
embed/                 embedding service client over a Unix socket
  embed.go             Client: Ready, Query (instruction, 10 s), Chunks (60 s), State epoch per readiness change, errors
  embed_test.go        epoch moves, query instruction vs none, 5xx unavailable, wrong dimension retried once
  embedtest/           test fake of the embedder
    fake.go            temp-socket server: bag-of-words vectors, seed (other model), noise, dim, down, call counts
index/                 sole pending_changes consumer: chunk tables, FTS per tier, embed backlog
  helpers_test.go      store fixture, chunk/backlog snapshots, rebuild oracle, coverage + FTS consistency checks
  index.go             Indexer: Run (version check, drain on signal, retry), Drain, plan, apply (ack in write tx), affected
  index_integration_test.go  (integration) Run woken by commits: edits, replies, deletes, join → joined FTS, leave → back
  index_test.go        metadata, one-thread edit, deletes, parent leaving timeline, 999-row page, replay, tiers, rebuild
  load.go              read + render a conversation's messages from the content columns (names, files; empty ones left out)
  members.go           Members: chunks' member messages rendered as chunks hold them (search's message-level filter)
  migration_integration_test.go  (integration) schema-10 archive with raw rows migrated: records equal apply's, chunk input unchanged
  measure_test.go      (build tag measure) rule verdict per conversation and a full rebuild (time, chunks per tier) over ~/tmp/slack-cli-measure
  monitoring.go        the monitoring rule (95% bot posts over 100 messages), writer.classify per pass → SetMonitoringAuto
  monitoring_test.go   cards render, empty messages unchunked, rule table, auto tier move and back, override moves, no adds
  oracle_test.go       random inserts/replies/edits/deletes/renames, tiny pages; each drain equals a full rebuild
  query.go             Pending (queued changes or users), Lexical (filtered bm25 on chunks_fts_<tier>, OR or AND), HoldingAll
  query_test.go        Lexical filters, tiers, limit, AND, query syntax as plain text; Pending per team
  timeline.go          windows: seeds a timeline change can reach plus their context; window chunks
  users.go             user changes → one pass per conversation naming them (chunk_users); last acks, others fence
  users_test.go        rename re-renders text + FTS, adds only changed chunks, no-op user, pending, purge fence
  version.go           CheckVersions: other/missing chunker version → drop, rebuild rows, one reset, record version
  write.go             replace a chunk set (ids kept, members + named users, add/remove backlog; monitoring never adds), moveTier
vector/                vector addon: pgvector index, embedder gate, backlog worker, dense query — see vector/CLAUDE.md
dense.go               DenseLeg, dense leg: vector tiers only, validated per tier + hash, --all filter, footers; semantic: similarity, remote
dense_integration_test.go  (integration) real addon over pgvector: fusion, --limit units, monitoring re-embeds, rebuild reuse, semantic mode
dense_test.go          dense-only hit fused, dropped hits (gone, hash, tier), footer per reason, capped
fuse.go                Hit (score relative to its list's best), bm25 → relative, interleave by rank, Fuse (weighted RRF)
freshness.go           summarize: one block for searched conversations without a result (worst state, conservative bounds)
freshness_test.go      worst state, latest oldest, absent bounds, older_remaining, partial reasons, one block as is
group.go               hits → units (padded chunk spans, merged on touch, ranked by best chunk), best --limit kept; weeks, days, prelude, cut
group_test.go          spans (pad, merge, union, merged rank, day end, midnight), cut, far-apart thread hits, parent in span, run padding, weeks
helpers_test.go        bound store fixture: members, five conversation kinds, current coverage, drain, ts per day
knee.go                Knee bounds (provisional; lexical, fused, dense), Trim: floor, knee cut on sorted curve, ceiling clamp, rescue
plan.go                filters → ids: --channel/--dm/--user, kinds, ts bounds, searched tiers, --mode legs + semantic refusals; allows
prep.go                Terms: lowercased letter/digit runs, stopwords, dedup, all-stopword fallback
rank_test.go           Terms, trim curves (rescue, clamp, unsorted), relative, interleave, Fuse one and two legs
search.go              Searcher.Search: one read snapshot, legs per --mode, validate, sieve, fuse, cap, trim, group; footers, freshness + summary
sieve.go               message filter (a member meets --user/--since/--until, + a word for keyword); words; --all via HoldingAll
sieve_test.go          date and user drops counted in dropped, dense needs no word, whole-word and diacritic matching
mode_test.go           --mode keyword/semantic skip a leg, semantic refusals (usage, remote), similarity + dense knee, --all
monitoring_test.go     --monitoring tier alone, default excludes, named monitoring channel, auto classify and off, dense leg skipped
search_test.go         scope and unjoined, tier bm25 differ, filters, errors, stale candidates, --limit units after the cut, no_match, footers
validate.go            candidates kept only if every member message has its recorded revision and the tier/filters hold
```
<!-- END FILE TREE -->

## Layout rules

- Subpackages never import the parent `search` package (the query pipeline); if `index` ever needs
  pipeline code, move that code to a subpackage instead.
- `index/` gets its own map once it passes about 15 rows.
