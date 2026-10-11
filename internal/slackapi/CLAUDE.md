# slackapi

The daemon's Slack HTTP client for browser sessions: request shape, pacing, retry, error mapping, and
redaction. The rules every caller follows are in the Slack HTTP contract of `../../CLAUDE.md`.

## Scope

Everything under `internal/slackapi/`. No nested CLAUDE.md.

## File tree

Use this tree as a map — scan it to find the parts your task touches, then go straight there.

<!-- BEGIN FILE TREE -->
```
boundary_test.go              mutation ambiguity on bad replies, no redirects, 429 push before body, slow credentials
client.go                     Session/Credentials, Options, request shape, envelope decode, d-cookie rotation report
client_test.go                request shape, host allowlist, error mapping, rotation, raw JSON, paging
errors.go                     SlackError, SessionInvalidError (ErrSessionInvalid), ErrSessionReplaced, RateLimited, Transport, Ambiguous
helpers_test.go               fake clock, scripted RoundTripper, test client
integration_test.go           (integration) wrappers over fakeslack fixtures, shared 429 backoff, resets, mutations
methods_drafts.go             native drafts, paged list/info, send-once create/update/delete, same-precision version fence
methods_draft_send.go         native draft text/file publication, routing fields, server consumption, exact returned message ts
methods_boot.go               auth.test, client.userBoot, client.counts
methods_files.go              files.getUploadURLExternal, completeUploadExternal (once), files.info; FileObject shares
methods_conversations.go      conversations.list/history/replies/members, page iterators, HistoryLimit=999
methods_personal.go           saved.*, reminders.add, conversations/thread mark, ThreadsView paged (current_ts, reply state), users.channelSections.*
methods_search.go             search.messages one page (SearchParams, SearchMatch.ThreadTS from the permalink), SearchLimit
methods_ssb.go                WebToken: /ssb/redirect page → xoxc + team id; 3xx = cookie_rejected
methods_users.go              users.list (paged), users.info
methods_write.go              chat.postMessage/update/delete, reactions add/remove/get, conversations open/join/leave/info
methods_ws.go                 client.getWebSocketURL → dial URL (token, gateway_server); handshake: wss://*.slack.com only, d cookie
priority_test.go              paced background calls yield to search; foreground calls retain shared rate spacing
pace.go                       per-login pace clock: spacing, Retry-After push, background search-priority admission
pace_test.go                  interval, push wakes sleepers, never shrinks, cancel holds no slot
page.go                       Pages cursor iterator (repeat guard), raw-preserving decode
redact.go                     Redact (tokens, cookies, file URLs), redacting slog handler
redact_test.go                every secret kind, log lines and error strings scrubbed
retry.go                      attempt loop: reads retry 5xx/reset/429 with backoff; mutations once, ambiguity; PinGeneration refuses other sessions
retry_test.go                 backoff, 429 push, budget overflow, mutation never retried, Retry-After parsing
transfer.go                   UploadBytes (multipart, bearer + d), Download (3xx = ErrLoginPage); https *.slack.com only
transfer_test.go              multipart shape and exact length, pinned generation refused, download statuses
webtoken_integration_test.go  (integration) WebToken over fakeslack: token, rejected cookie, faults, host check
```
<!-- END FILE TREE -->

## Session expiry has one hook

`Options.OnSessionInvalid` fires for every `ErrSessionInvalid`, from `Call` and from `WebToken`. The daemon's
`session` package uses it as the single place that marks a login expired; callers do not mark expiry themselves.
