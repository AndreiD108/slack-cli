# inbox

Named subscriptions over the permanent local change journal, with manual batches or one approved
webhook receiver. No Slack writes. See `../../CLAUDE.md` for shared contracts.

## Scope

Everything under `internal/inbox/`. No nested CLAUDE.md.

## File tree

Use this tree as a map — scan it to find the parts your task touches, then go straight there.

<!-- BEGIN FILE TREE -->
```
batch.go            durable manual collection, scoped acknowledgement tokens and duplicate receipts; age-purge invalidation
batch_test.go       restart replay, counts, filter/mode changes, cursor fences and concurrent reset/ack
delivery.go         selected-event timing, frozen payload, durable retry reservation and fenced acknowledgement
delivery_test.go    fake clock/RNG, excluded ranges, mode preservation, frozen retries and restart
finalization_test.go stale successful/failed responses and timeout recovery with a live worker context
inbox.go            atomic lifecycle, selection validation, identity fences and worker cancellation
inbox_test.go       independent starts, time ties, reset fencing, restart, purge and concurrent registration
mode.go             delivery ownership changes; pending members preserved, acknowledgement authority replaced
purge_test.go       age purge clears only batches that lost a member; the next read builds a new one
purge_webhook_test.go age purge drops a frozen webhook payload and retry, rotates its generation, keeps progress
position.go         reusable journal cursors, recorded-time starts, visible clamping and safe wire conversion
repo.go             subscription SQL, generation-fenced lifecycle and transactional journal counts
transport.go        bounded POST, loopback HTTP, no redirects/proxy, exact JSON acknowledgement and Retry-After
transport_test.go   URL boundaries, secret redaction, invalid acknowledgements, timeout/lost response and crash backoff
webhook.go          approved destination, encrypted bearer, configuration generations, pause/resume/remove
worker.go           independent per-inbox jobs, journal/config wakeups, cancellation and shutdown drain
worker_test.go      in-flight lifecycle races, render fencing, paused retry and independent consumers
```
<!-- END FILE TREE -->

## Delivery fences

- Subscription SQL belongs here; journal SQL belongs in store. Both share TeamTx snapshots.
- Register a job under the service mutex before it reads configuration. Lifecycle changes commit before canceling it.
- Rendering and HTTP stay outside database transactions. Payload installation and results recheck inbox/configuration generations and pending authority.
- Reserve the retry deadline before HTTP, including its timeout window. A crash must neither recollect a pending batch nor reset backoff.
- Excluded-only ranges advance internally without HTTP, including progress-only manual batches attached later.
- Receiver delivery is at least once. Keep bytes fixed until acknowledgement; delete transient payload with the acknowledgement transaction.
