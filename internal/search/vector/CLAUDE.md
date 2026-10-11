# vector

The optional vector addon: chunk vectors in a Postgres pgvector database, filled from the store's
`embed_backlog` by a worker, guarded by an embedder compatibility gate, and queried by search's dense leg.
See `../CLAUDE.md` for the search pipeline it plugs into.

## Scope

Everything under `internal/search/vector/`. No nested CLAUDE.md.

## File tree

Use this tree as a map — scan it to find the parts your task touches, then go straight there.

<!-- BEGIN FILE TREE -->
```
pgtest/                  (integration) shared pgvector container for tests
  pgtest.go              one container per test binary, a fresh database per DSN call, podman env, Main stops it
compat.go                sentinels (3 × query/chunk), threshold, validate (first, match, mismatch → advance), embedChecked
compat_test.go           gate: model/size changes, inconsistent replies preserve data, recovery without restart, stale batch
dense.go                 pgIndex.Dense: filters, relaxed iterative HNSW scan (20,000 tuples), exact re-sort, distance per hit
index.go                 Meta, stored, put, sentinel, Query, Hit, errGenerationMoved, dbError, index interface
lifecycle_test.go        silent model swap caught, database outage → health → recovery, stranded embedder_changed cleared
mem_test.go              memIndex (pgIndex semantics in memory), fixture: temp store, fake embedder, chunk/edit/remove, settle
pg.go                    pgIndex (30 s per call): generation, sentinels, Stored, Reusable, Apply (sources read first), Page
pg_generation_integration_test.go  (integration) advance rollback, concurrent old write fenced before deletion
pg_integration_test.go   (integration) bootstrap, missing db, drain + edit, filters, swap, stale write, hash exchange, fault
pg_rebuild_integration_test.go  (integration) dimension change, resumed backfill, fixed-column upgrade, mixed dimensions
schema.go                openPG, EnsureDimensions: advisory-locked DDL, halfvec upgrade, partial HNSW indexes, failures → reasons
source.go                SQLite side: backlog, rebuild rows in scope, depth, chunks, chunk pages, ack, reset(all) enqueue
vector.go                Addon (nil = off), New, unavailable reasons in order, gate, Health, Dense (epoch re-check)
priority_test.go         background pause/cancel/resume without blocking foreground dense queries
worker.go                Run, reset and embed batches yield to searches; connect, validate and drain backlog
worker_test.go           add/edit/remove, copy by hash, metadata-only refresh, reset scope and rebuild wait, pause, Run
```
<!-- END FILE TREE -->

## Rules

- Rows are keyed by the store's archive id (`store.ArchiveID`), so archives sharing one database never mix chunk
  ids. The generation and sentinels are per archive too.
- One gate state covers reads and writes: the dense leg and the worker run only while the generation is validated
  under the embedder's current epoch (`embed.Client.State`). Every embed request also carries the first sentinel
  (`embedChecked`); a moved sentinel sends the gate back to pending, which catches a model swapped between calls.
  A batch is discarded when the gate moved while it was embedding, and `Apply` refuses a stale generation.
- Sentinel replies determine vector size (64–4000); query and chunk modes must agree before index preparation.
  A model or size change queues a durable SQLite reset before advancing the generation. The advance deletes
  only this archive's vectors and old sentinels, then backfills from SQLite. Invalid replies leave vectors intact
  and retry without a daemon restart.
- The embedding column holds mixed dimensions. Dense queries must use the same fixed cast and dimension
  predicate as the partial HNSW index, including with generic prepared plans.
- A reset reconciles: it syncs every current chunk of its scope (vectors are copied when the hash is unchanged),
  then deletes rows with no chunk. It waits while `pending_changes` holds `rebuild` rows in its scope, because
  rebuild passes queue no `add` rows.
- The smoke daemon runs with the addon off. With the dense leg on, every query returns nearest chunks, so the
  keyword lanes' exact results and no_match checks would not hold. `test/smoke/vector_test.go` runs the addon
  in-process against the real embedder and Postgres.
