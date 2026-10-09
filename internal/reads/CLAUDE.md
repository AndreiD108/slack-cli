# reads

Read commands answered from the local store, never Slack: rows mapped to wire records, opaque cursors, freshness
blocks per scope, and exact name resolvers. See `../../CLAUDE.md` for the agent output contract and freshness fields.

## Scope

Everything under `internal/reads/`, `resolve/` included. No nested CLAUDE.md.

## File tree

Use this tree as a map — scan it to find the parts your task touches, then go straight there.

<!-- BEGIN FILE TREE -->
```
conversations.go     list (name order, DMs first), get (+ history freshness), resolve, OneConversation (exact one); DM/group DM members
directory_test.go    conversation and member filters, paging, resolve matches and not_found next steps
freshness.go         freshness blocks: conversation (stale without live feed), directory (current if listed since feed live)
freshness_test.go    block per state, feed off, history cap, unjoined partial by design, directory; batch equals per-conversation
helpers_test.go      seeded bound store: users, channels, DM, group DM, messages
members.go           list, get, resolve; member record (profile email/title/tz); id → name lookup
messages.go          history (top-level, newest first), get (tombstone shown), thread replies (parent first)
messages_test.go     history paging/bounds, foreign cursors, tombstone get, replies parent first + pending, rendering
personal.go          saved list, reminders list (due only), sections list; SavedRecord, SectionRecord, last_read lookup
personal_test.go     saved states/times/paging, foreign cursor, filters; resource freshness by refresh time; last_read
reads.go             Reader, Scope (team, workspace, feed live since, listing starts), conversation freshness (single and batch), paging
render.go            message records: reactions, files, mentions/links from text and blocks (rich text, mrkdwn), authors, permalink
resolve/             exact name → identity resolvers; every candidate, never a silent pick
  resolve.go         Members (id/handle/display/real/email), Conversations (id, #name, @member DMs), ProfileOf
```
<!-- END FILE TREE -->
