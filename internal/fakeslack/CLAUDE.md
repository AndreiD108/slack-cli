# fakeslack

A fake Slack for tests in any package: the HTTP API with session auth and faults, the websocket side, the
`/ssb/redirect` boot page, fixtures, and a workspace simulator. See `../../CLAUDE.md` for the Slack HTTP contract it
mirrors.

## Scope

Everything under `internal/fakeslack/`. No nested CLAUDE.md. Fixture files under `testdata/` are not listed one by
one.

## File tree

Use this tree as a map — scan it to find the parts your task touches, then go straight there.

<!-- BEGIN FILE TREE -->
```
fakeslack.go         session auth, fixtures/scripted replies, faults (429, reset, 5xx, Slack error, Set-Cookie, Before), raw routes
fakeslack_test.go    auth mirrors Slack (encoded d only); fixtures valid and synthetic
fixtures.go          Fixture loader for testdata/, EventFixtures (testdata/events); ServeFixtures wires every wrapper's method
testdata/            synthetic Slack replies per method, paged where Slack pages; events/: sanitized live websocket events
socket.go            websocket side: getWebSocketURL, credential check, hello, pongs; Push, Drop, Silence, WaitConnected
webpage.go           GET /ssb/redirect: boot page with api_token/team_id for the right d, else 302
workspace.go         Workspace simulator: conversations, group DM members, membership, members-only, history, threads, edits, bot cards, plan cutoff
workspace_drafts.go  native draft state, attached composer conflicts, six-digit conditional writes, paging and terminal info
workspace_draft_send.go native draft publication, rich text, client message identity and terminal draft state
workspace_files.go   upload URL/bytes, private or shared completion (ShareOnly), files.info (delay), downloads
workspace_personal.go ServePersonal: saved.* (reminders as Later items), marks, thread view paged by current_ts/limit, SubscribeThread, channelSections
workspace_search.go  search.messages: public or member conversations, words + after:date, pages from 1 newest first, reply thread_ts in permalink
workspace_writes.go  ServeWrites: post/update/delete (escaped text), reactions (thumbsup → +1), open, join/leave, info; React helper
```
<!-- END FILE TREE -->
