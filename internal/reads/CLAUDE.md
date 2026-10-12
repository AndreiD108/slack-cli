# reads

Read commands answered from the local store, never Slack: rows mapped to wire records, opaque cursors, freshness
blocks only while hydrating or with sync off, and exact name resolvers. See `../../CLAUDE.md` for the agent output contract and freshness fields.

## Scope

Everything under `internal/reads/`, `resolve/` included. No nested CLAUDE.md.

## File tree

Use this tree as a map — scan it to find the parts your task touches, then go straight there.

<!-- BEGIN FILE TREE -->
```
conversations.go     list (name order, DMs first), get (+ history freshness), resolve, OneConversation (exact one); DM/group DM members, monitoring
directory_test.go    conversation and member filters, paging, resolve matches and not_found next steps
drafts.go            local draft list/get, native content rendering, identity-bound cursors, hydrating until first listing
drafts_test.go       listing freshness, scheduled rendering, unopened DM destination, identity-bound paging
enumerate.go         messages list: author resolution, identity/filter cursor, ordered enrichment, all-scope freshness
enumerate_test.go    paging, cursor fences, unknown authors, rendering, freshness, concurrent conversation creation/join
fold.go              SummarizeFreshness: one block for hydrating no-result conversations, latest shared oldest_ts
fold_test.go         latest oldest, absent bounds, singleton
freshness.go         Present (hydrating only, or one login block when sync is off); conversation and directory blocks
freshness_test.go    hydrating to the floor per kind, directory listing, Present filter, sync-off login block, batch equals single
helpers_test.go      seeded bound store: users, channels, DM, group DM, messages
members.go           list, get, resolve; member record (profile email/title/tz); id → name lookup
around.go            messages around: anchor + nearest neighbours in its thread or the top level; thread or conversation freshness
around_test.go       --replies page + pending thread blocks + cursor split; around containers, edges, one anchor, tombstone not_found
messages.go          history (newest first; --replies + pending thread blocks; --contains in cursor scope), get (tombstone), thread replies, replies pending vs stored
measure_test.go      (measure) per-field history bytes on an external archive copy; requires SLACK_CLI_MEASURE_TEAM
messages_test.go     history paging/bounds, --contains and cursor fences, tombstone get, replies parent first + pending, all-stored not pending, full vs compact
personal.go          saved list, reminders list (due only), sections list; SavedRecord, SectionRecord, last_read lookup
personal_test.go     saved states/times/paging, foreign cursor, filters; resource freshness by refresh time; last_read
reads.go             Reader, Scope (sync off, listings, history settings), conversation freshness (single and batch), paging
journal.go           retained event references with stable identities, current content and conversation coverage
journal_test.go      current versus historical content, tombstones, unavailable messages and identity fences
render.go            message records (compact or full) from the content columns: reactions, files, mentions/links, attachments
resolve/             exact name → identity resolvers; every candidate, never a silent pick
  resolve.go         Members (id/handle/display/real/email), Conversations (id, #name, @member DMs), ProfileOf
```
<!-- END FILE TREE -->
