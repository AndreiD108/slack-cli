# reads

Read commands answered from the local store, never Slack: rows mapped to wire records, opaque cursors, freshness
blocks per scope, and exact name resolvers. See `../../CLAUDE.md` for the agent output contract and freshness fields.

## Scope

Everything under `internal/reads/`, `resolve/` included. No nested CLAUDE.md.

## File tree

Use this tree as a map — scan it to find the parts your task touches, then go straight there.

<!-- BEGIN FILE TREE -->
```
conversations.go     list (name order, DMs first), get (+ history freshness), resolve, OneConversation (exact one); DM/group DM members, monitoring
directory_test.go    conversation and member filters, paging, resolve matches and not_found next steps
drafts.go            local draft list/get, native content rendering, identity-bound cursors, 30-second polling freshness
drafts_test.go       poll freshness, scheduled rendering, unopened DM destination, identity-bound paging
enumerate.go         messages list: author resolution, identity/filter cursor, ordered enrichment, all-scope freshness
enumerate_test.go    paging, cursor fences, unknown authors, rendering, freshness, concurrent conversation creation/join
fold.go              SummarizeFreshness: conservative shared fold of no-result conversation blocks
fold_test.go         worst state, latest oldest, absent bounds, older_remaining, partial reasons, singleton
freshness.go         freshness blocks: conversation (stale without live feed), directory (current if listed since feed live)
freshness_test.go    block per state, feed off, history cap, unjoined partial by design, directory; batch equals per-conversation
helpers_test.go      seeded bound store: users, channels, DM, group DM, messages
members.go           list, get, resolve; member record (profile email/title/tz); id → name lookup
around.go            messages around: anchor + nearest neighbours in its thread or the top level; thread or conversation freshness
around_test.go       --replies page + pending thread blocks + cursor split; around containers, edges, one anchor, tombstone not_found
messages.go          history (top-level, newest first; --replies + pending thread blocks), get (tombstone shown), thread replies, replies_pending
measure_test.go      (measure) per-field history bytes on an external archive copy; requires SLACK_CLI_MEASURE_TEAM
messages_test.go     history paging/bounds, foreign cursors, tombstone get, replies parent first + pending, rendering full vs compact
personal.go          saved list, reminders list (due only), sections list; SavedRecord, SectionRecord, last_read lookup
personal_test.go     saved states/times/paging, foreign cursor, filters; resource freshness by refresh time; last_read
reads.go             Reader, Scope (team, workspace, feed live since, listing starts), conversation freshness (single and batch), paging
journal.go           retained event references with stable identities, current content and conversation coverage
journal_test.go      current versus historical content, tombstones, unavailable messages and identity fences
render.go            message records (compact or full) from the content columns: reactions, files, mentions/links, attachments
resolve/             exact name → identity resolvers; every candidate, never a silent pick
  resolve.go         Members (id/handle/display/real/email), Conversations (id, #name, @member DMs), ProfileOf
```
<!-- END FILE TREE -->
