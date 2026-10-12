# auth

The encrypted login registry and the login ceremony. Auth commands and the daemon are the only processes
that decrypt it; see `../../CLAUDE.md` for the wider system.

## Scope

Everything under `internal/auth/`. No nested CLAUDE.md.

## File tree

Use this tree as a map — scan it to find the parts your task touches, then go straight there.

<!-- BEGIN FILE TREE -->
```
browser/                        owned visible Chromium process, isolated profile, bounded Slack cookie capture
  browser.go                    Capture: human sign-in, scoped cookie capture, cancellation and owned profile cleanup
  signin.go                     normal browser without debugging until human quits; bounded process handoff
  signin_integration_test.go    two-phase cookie persistence, absent sessions, cancellation, timeout and cleanup
  bridge.go                     private pipe to one capability-authenticated WebSocket; no discovery, Origin refused
  bridge_integration_test.go    capability/Origin checks, pipe framing, single-owner race, shutdown and safe launch flags
  process.go                    minimal browser flags, private protocol pipes, owned process start/wait/stop
  process_unix.go               dedicated process group for Linux/macOS browser descendants
  process_other.go              process-stop fallback on platforms where guided capture is refused
  browser_integration_test.go   real visible browser: local login page, cancellation, timeout, close and profile removal
  discover.go                   installed Linux/macOS browser selection, executable override, GUI requirement
  discover_test.go              missing executable, headless Linux, pre-launch cancel, isolated command paths and environment
ceremony/                       guided/manual login, identity confirmation, new consent or preserved renewal
  acquire.go                    browser-or-cookie choice, hidden cookie retries, WebToken/AuthTest and identity confirmation
  acquire_integration_test.go   manual retries, guided failure without fallback, identity confirmation and renewal rollback
  reset.go                      human consent reset: hidden double entry, selected identity and generation fence
  ceremony.go                   Run, Prompter (Secret/Line/Select), smoke Preset, history days, NormalizeCookie, identity check
  ceremony_integration_test.go  (integration) login over fakeslack: stored session, failures store nothing
  ceremony_test.go              NormalizeCookie: encoded, prefixed, and rejected values
crypto.go                       HKDF-SHA256 → AES-256-GCM envelope, app key, machine-source AAD, strict decode
secrets.go                      machine-bound webhook bearer encryption, separate purpose and inbox identity AAD
crypto_test.go                  seal/open, wrong machine, tamper, malformed envelopes, verifier
history_test.go                 history days bounds and floor, unjoined override (inherit, 0, clear), adoption, anchor kept on re-login
errors.go                       LoginStep, ExpiredError, NoActiveLogin, UnknownLogin failures
machine.go                      machine identity: linux machine-id (dbus fallback), macOS IOPlatformUUID
manager.go                      Put/CheckPut (one user per team; verifier/anchor/override kept), Use, SetSync(SyncSettings), Remove, MarkExpired
manager_test.go                 generations never reused, team/user conflicts, active selection, refused remove, stale expiry
registry.go                     Registry/Login/Expiry/Summary schema, rescan/history bounds, History.Floor (per-kind floor), adoption, Resolve
reset.go                        verifier-only update under the registry lock, selected-session generation fence
reset_test.go                   renewal preserves current verifier/settings; reset preserves credentials and refuses changed sessions
store.go                        registry file: dir flock, temp+rename+dir sync, 1 MiB cap, unreadable → auth failure
store_test.go                   permissions, no-change skip, failed rename, concurrent updates, wrong machine
verifier.go                     Argon2id consent verifier (t3, 64 MiB, p4), pinned parameters
workspace.go                    NormalizeWorkspace (name/host/URL → host), DefaultName
```
<!-- END FILE TREE -->

## Write through Manager only

Every registry change goes through `Manager` methods, which run inside `Store.Update` (flock, re-read, atomic
replace) and bump `Revision`. A write outside it can lose a concurrent `MarkExpired` from the daemon. Sync
enablement is `SetSync`; the registry is its only record. Renewal preserves the current verifier inside
that same lock. `ResetConsent` changes only the verifier and fences the session generation.

## Browser authentication boundary

The human signs in with a fresh profile and no debugging or automation. After the human quits,
the command reopens only that profile at about:blank to read Slack cookies through private debugging
pipes. It never uses an existing profile or a public CDP endpoint. A one-connection bridge supplies chromedp with a random in-memory capability; no endpoint
or protocol diagnostics may reach output. Do not inherit chromedp automation defaults for credential entry.
Browser integration needs an installed browser and GUI. Synthetic tests on Linux can use
`xvfb-run -a env WAYLAND_DISPLAY= XDG_SESSION_TYPE=x11 make test-integration` to avoid desktop windows.
