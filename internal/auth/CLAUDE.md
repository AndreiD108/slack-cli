# auth

The encrypted login registry and the login ceremony. Auth commands and the daemon are the only processes
that decrypt it; see `../../CLAUDE.md` for the wider system.

## Scope

Everything under `internal/auth/`. No nested CLAUDE.md.

## File tree

Use this tree as a map — scan it to find the parts your task touches, then go straight there.

<!-- BEGIN FILE TREE -->
```
ceremony/                       `auth login` steps: d cookie → /ssb/redirect xoxc → auth.test identity → consent → commit
  ceremony.go                   Run, Prompter (Secret/Line), smoke Preset, history days prompt, NormalizeCookie, identity check
  ceremony_integration_test.go  (integration) login over fakeslack: stored session, failures store nothing
  ceremony_test.go              NormalizeCookie: encoded, prefixed, and rejected values
crypto.go                       HKDF-SHA256 → AES-256-GCM envelope, app key, machine-source AAD, strict decode
secrets.go                      machine-bound webhook bearer encryption, separate purpose and inbox identity AAD
crypto_test.go                  seal/open, wrong machine, tamper, malformed envelopes, verifier
history_test.go                 history days bounds and floor, adoption of older registries, anchor kept on re-login, SetSync days
errors.go                       LoginStep, ExpiredError, NoActiveLogin, UnknownLogin failures
machine.go                      machine identity: linux machine-id (dbus fallback), macOS IOPlatformUUID
manager.go                      Put/CheckPut (one login, one user per team; anchor kept), Use, SetSync(SyncSettings), Remove(authorize), MarkExpired
manager_test.go                 generations never reused, team/user conflicts, active selection, refused remove, stale expiry
registry.go                     Registry/Login/Expiry/Summary schema, rescan and history days bounds, HistoryFloor, adoption, Resolve, validation
store.go                        registry file: dir flock, temp+rename+dir sync, 1 MiB cap, unreadable → auth failure
store_test.go                   permissions, no-change skip, failed rename, concurrent updates, wrong machine
verifier.go                     Argon2id consent verifier (t3, 64 MiB, p4), pinned parameters
workspace.go                    NormalizeWorkspace (name/host/URL → host), DefaultName
```
<!-- END FILE TREE -->

## Write through Manager only

Every registry change goes through `Manager` methods, which run inside `Store.Update` (flock, re-read, atomic
replace) and bump `Revision`. A write outside it can lose a concurrent `MarkExpired` from the daemon. Sync
enablement is `SetSync`; the registry is its only record.
