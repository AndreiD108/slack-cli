# scripts

Binary release preparation and the shared installer lifecycle. See `../CLAUDE.md` for project contracts.

## Scope

Everything under `scripts/`. No nested maps.

## File tree

Use this tree as a map — scan it to find the parts your task touches, then go straight there.

<!-- BEGIN FILE TREE -->
```
install/                standalone verified download or explicit source build; shared service lifecycle
  install.sh            argument parsing, repository/version resolution, checksum gate, helper loading
  run.sh                paths, binary, user service, health/version checks, upgrade, uninstall and purge
  assets.sh             stable helper/notice/skill assets, release VERSION (absent for source installs), opt-in skill ownership and owned-only unlink
  common.sh             platform/WSL detection, service rendering, paths document parsing
  units/                systemd and launchd templates
    slack-cli.service.tmpl              systemd user service, pinned paths and optional daemon.env
    com.slack-cli.daemon.plist.tmpl      launchd agent, pinned paths and daemon.env loader
  test/                 isolated HOME and fake services; make test-install
    install_test.sh     source lifecycle, paths, rendering, WSL, health waits, stop failures
    binary_test.sh      release fixtures, checksums, preservation, versions/platforms, skill ownership, offline purge
    stubs/              fake commands with call recording; no real service or download
      _record           append command arguments to STUB_LOG
      _socket           real socket inode for fake daemon state
      curl              copy selected local release fixture; injected download failure
      fake-slack-cli    version, paths, health and empty login list
      git               selected synthetic source version
      go                fake build and GOROOT; forbidden-Go check
      launchctl         fake load/start/stop, survivor injection
      loginctl          Linger=no
      systemctl         fake restart/health/stop states and failures
      uname             selected OS and architecture
release/                offline candidate builds; published by the tag-triggered workflow
  build.sh              four vendored targets, versioned archives, standalone installer and checksums
  notices.sh            all vendor legal files plus Go runtime notices, inventory and hashes
```
<!-- END FILE TREE -->

## Release boundary

- Repository/version resolution belongs to `install/install.sh`. Latest resolves once through `VERSION`, then all assets use that tag.
- Bundled shell code runs only after archive verification. Checksums share the publisher's trust boundary; they are not signatures.
- Non-purge uninstall retains installer assets and paths.json so later purge needs neither Go nor a download.
- Skill opt-in survives upgrades. A link is owned only when its recorded path and current target both match.
- Release builds collect all vendored legal metadata, including nested notices; this is a conservative superset, not a linked-module claim.
- Scripts prepare artifacts only; `.github/workflows/release.yml` publishes them when a `v*` tag is pushed. Tags and remotes require separate authorization.
