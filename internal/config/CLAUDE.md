# config

Path and settings resolution for both the CLI and the daemon, and the human's next steps for the daemon's service
(start, restart, vacuum). Paths come only from here; `slack-cli paths` prints them for scripts. See `../../CLAUDE.md`
for the IPC and install contracts that depend on these names.

## Scope

Everything under `internal/config/`. No nested CLAUDE.md.

## File tree

Use this tree as a map — scan it to find the parts your task touches, then go straight there.

<!-- BEGIN FILE TREE -->
```
paths.go          socket/data/config resolution: SLACK_CLI_* → XDG → platform default; sun_path cap
paths_test.go     resolution table per platform, rejected values
service.go        StartStep/RestartStep/VacuumStep: systemctl --user / launchctl commands; unit and label names install.sh uses
service_test.go   step text per platform; names match install.sh and its templates
settings.go       daemon settings: per-file upload cap (SLACK_CLI_UPLOAD_LIMIT_MB, default 100 MB)
settings_test.go  upload cap default, MB values, rejected values
smoke.go          smoke env names, SmokeRoot: SLACK_CLI_SMOKE=1 + config override + .smoke-root marker
smoke_test.go     smoke root accepted only with all three conditions
vector.go         vector addon settings: DSN + local embedder socket, Problem instead of start failure
vector_test.go    off, socket default, explicit values, each problem case
```
<!-- END FILE TREE -->
