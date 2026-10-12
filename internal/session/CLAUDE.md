# session

The daemon's per-login runtimes: credentials and the Slack client, the services a login runs, expiry (one place),
and the binding of each login to its team's archive. The HTTP seam resolves the login header and checks consent
codes before a mutation body is read. See `../../CLAUDE.md` for the IPC contract.

## Scope

Everything under `internal/session/`. No nested CLAUDE.md.

## File tree

Use this tree as a map — scan it to find the parts your task touches, then go straight there.

<!-- BEGIN FILE TREE -->
```
archive.go                  bind each login to its team at reload (another user's archive blocks it), PurgeWorkspace, Maintain
archive_test.go             second user blocked until purge, re-login moves the write scope, purge restarts services, Maintain halts all
expiry_integration_test.go  (integration) invalid_auth from fakeslack expires login, Route answers auth, ReadRoute admits it
http.go                     LoginOf header, consent Verify (1 s failure delay), Consented (verified scope pinned), Route, ReadRoute (expired ok)
http_test.go                Consented: missing/wrong code or unknown login refused before the body; verified generation passed
local.go                    local service registration and lifecycle independent of Slack sync/expiry
local_test.go               sync-off/expired delivery, cancellation drain and nonoverlapping restart
runtime.go                  Runtime: Credentials, client, Scope, remote/local service drain; expiry stops remote jobs
runtime_test.go             interleavings: expiry before start, stale rejection, slow workers, Close waits
session.go                  Manager: Register services, Reload (restart on new generation), expire (one place), Login(s), Reader (expired ok), Close
session_test.go             lifecycle: enable/disable/expire/re-login/remove/close, stale rejection, Verify
```
<!-- END FILE TREE -->
