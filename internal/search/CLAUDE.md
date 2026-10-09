# search

The search subsystem: chunking messages, keeping the chunk index current from the store's
`pending_changes` queue, and the query pipeline that answers `slack-cli search` (vector addon later). See `../../CLAUDE.md` for the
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
fuse.go                Hit (score relative to its list's best), bm25 → relative, interleave by rank, Fuse (weighted RRF)
group.go               hits → conversations, ISO weeks, UTC days, thread/run units; runs merge when padded spans touch
group_test.go          thread across days, two hits in one thread, run padding within the day, merges, weeks, DM members
helpers_test.go        bound store fixture: members, five conversation kinds, current coverage, drain, ts per day
knee.go                Knee bounds (provisional), trim: floor, knee cut on sorted curve, ceiling clamp, rescue
plan.go                filters → ids: --channel/--dm/--user resolvers, kinds, ts bounds, searched tiers; allows
prep.go                Terms: lowercased letter/digit runs, stopwords, dedup, all-stopword fallback
rank_test.go           Terms, trim curves (rescue, clamp, unsorted), relative, interleave, Fuse one and two legs
search.go              Searcher.Search: lexical leg per tier, validate, fuse, cap, trim, group; footers, gaps, freshness
search_test.go         scope and unjoined, tier bm25 differ, filters, errors, stale candidates, limit, no_match, footers
validate.go            candidates kept only if every member message has its recorded revision and the tier/filters hold
```
<!-- END FILE TREE -->

## Layout rules

- Subpackages never import the parent `search` package (the query pipeline); if `index` ever needs
  pipeline code, move that code to a subpackage instead.
- `index/` gets its own map once it passes about 15 rows.
