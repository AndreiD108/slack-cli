#!/usr/bin/env bash
# Shell tests for install.sh: rendering, platform detection, the WSL refusal,
# install, upgrade, and uninstall against a temp HOME with stubbed commands.
set -uo pipefail

HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
SCRIPT="$HERE/../install.sh"
UNITS="$HERE/../units"
STUBS="$HERE/stubs"
FAILED=0
CASE=""
TEST_GOROOT=$(go env GOROOT)

fail_case() {
	printf 'FAIL %s: %s\n' "$CASE" "$*" >&2
	FAILED=1
}
assert_contains() { case "$1" in *"$2"*) ;; *) fail_case "expected to contain [$2], got: $1" ;; esac }
assert_not_contains() { case "$1" in *"$2"*) fail_case "expected not to contain [$2], got: $1" ;; esac }
assert_file() { [ -e "$1" ] || fail_case "missing $1"; }
assert_no_file() { [ ! -e "$1" ] && [ ! -L "$1" ] || fail_case "unexpected $1"; }

# new_env sets T to a fresh root with HOME, run dir, stub state, and /proc fixture.
new_env() {
	CASE=$1
	T=$(mktemp -d)
	SOURCE_ARG=--source
	mkdir -p "$T/home" "$T/run" "$T/state" "$T/proc/1" "$T/proc/sys/kernel" "$T/proc/sys/fs/binfmt_misc"
	echo systemd >"$T/proc/1/comm"
	echo 6.17.0-generic >"$T/proc/sys/kernel/osrelease"
	: >"$T/calls"
	OS=Linux
	VERSION_UNDER_TEST=v1
}

# run_script <args...>: runs install.sh hermetically; sets OUT, ERR, CODE.
run_script() {
	local SOURCE_ARG=$SOURCE_ARG
	[ "${1:-}" != --uninstall ] || SOURCE_ARG=" "
	(cd "${RUN_CWD:-$T}" && env -i HOME="$T/home" PATH="$STUBS:/usr/bin:/bin" XDG_RUNTIME_DIR="$T/run" \
		STUB_LOG="$T/calls" STUB_STATE="$T/state" STUB_OS="$OS" STUB_VERSION="$VERSION_UNDER_TEST" STUB_GOROOT="$TEST_GOROOT" \
		SLACK_CLI_INSTALL_PROC="$T/proc" SLACK_CLI_INSTALL_HEALTH_SECONDS=2 ${EXTRA_ENV:-} \
		TMPDIR="${TMPDIR:-$T}" bash "$SCRIPT" ${SOURCE_ARG:---source} "$@") >"$T/out" 2>"$T/err"
	CODE=$?
	OUT=$(cat "$T/out")
	ERR=$(cat "$T/err")
}

calls() { cat "$T/calls"; }

# in_lib <function call...>: runs a function from the sourced script.
in_lib() {
	env -i HOME="$T/home" PATH="$STUBS:/usr/bin:/bin" STUB_OS="$OS" SLACK_CLI_INSTALL_PROC="$T/proc" \
		bash -c 'src=$1; shift; . "$(dirname "$src")/common.sh"; PROC_ROOT=$SLACK_CLI_INSTALL_PROC; "$@"' in_lib "$SCRIPT" "$@"
}

test_render_unit() {
	new_env render_unit
	local unit
	unit=$(in_lib render_unit "$UNITS/slack-cli.service.tmpl" '/h o/100%$x"q\b/slack-cli' '/c%d/daemon.env' \
		'/run/u 1/s.sock' '/d%x/slack-cli' '/c%d')
	assert_contains "$unit" 'ExecStart="/h o/100%%$$x\"q\\b/slack-cli" daemon'
	assert_contains "$unit" 'EnvironmentFile=-/c%%d/daemon.env'
	assert_contains "$unit" 'Environment="SLACK_CLI_SOCKET=/run/u 1/s.sock"'
	assert_contains "$unit" 'Environment="SLACK_CLI_DATA_DIR=/d%%x/slack-cli"'
	assert_contains "$unit" 'Environment="SLACK_CLI_CONFIG_DIR=/c%%d"'
	assert_contains "$unit" 'Restart=on-failure'
	assert_contains "$unit" 'StartLimitBurst=5'
	assert_not_contains "$unit" '@'
	rm -rf "$T"
}

test_render_plist() {
	new_env render_plist
	local plist
	plist=$(in_lib render_plist "$UNITS/com.slack-cli.daemon.plist.tmpl" '/U/a&b/slack-cli' '/U/c<d>/daemon.env' \
		'/U/data/daemon.log' '/U/s&.sock' '/U/data' '/U/c<d>')
	assert_contains "$plist" '<string>/U/a&amp;b/slack-cli</string>'
	assert_contains "$plist" '<string>/U/c&lt;d&gt;/daemon.env</string>'
	assert_contains "$plist" '<string>com.slack-cli.daemon</string>'
	assert_not_contains "$plist" '@'
	if command -v python3 >/dev/null 2>&1; then
		printf '%s' "$plist" | python3 -c '
import plistlib, sys
p = plistlib.loads(sys.stdin.buffer.read())
assert p["ProgramArguments"][3:] == ["/U/c<d>/daemon.env", "/U/a&b/slack-cli"], p
assert p["KeepAlive"] == {"SuccessfulExit": False} and p["RunAtLoad"] is True
assert p["EnvironmentVariables"] == {"SLACK_CLI_SOCKET": "/U/s&.sock", "SLACK_CLI_DATA_DIR": "/U/data",
                                     "SLACK_CLI_CONFIG_DIR": "/U/c<d>"}, p
' || fail_case "plist does not parse to the expected values"
	fi
	rm -rf "$T"
}

test_detect_platform() {
	new_env detect_platform
	[ "$(in_lib detect_platform)" = linux ] || fail_case "plain Linux not linux"
	touch "$T/proc/sys/fs/binfmt_misc/WSLInterop"
	[ "$(in_lib detect_platform)" = wsl ] || fail_case "WSLInterop not wsl"
	rm "$T/proc/sys/fs/binfmt_misc/WSLInterop"
	echo 5.15.153.1-microsoft-standard-WSL2 >"$T/proc/sys/kernel/osrelease"
	[ "$(in_lib detect_platform)" = wsl ] || fail_case "microsoft kernel not wsl"
	OS=Darwin
	[ "$(in_lib detect_platform)" = darwin ] || fail_case "Darwin not darwin"
	rm -rf "$T"
}

test_wsl_without_systemd_refuses_before_writing() {
	new_env wsl_refusal
	touch "$T/proc/sys/fs/binfmt_misc/WSLInterop"
	echo init >"$T/proc/1/comm"
	run_script
	[ "$CODE" = 1 ] || fail_case "exit $CODE, want 1"
	assert_contains "$ERR" '[boot]'
	assert_contains "$ERR" 'systemd=true'
	assert_contains "$ERR" 'wsl.exe --shutdown'
	assert_contains "$ERR" 'Nothing was installed.'
	[ -z "$(find "$T/home" -mindepth 1)" ] || fail_case "wrote into HOME: $(find "$T/home" -mindepth 1)"
	assert_not_contains "$(calls)" 'go '
	rm -rf "$T"
}

test_path_override_refused() {
	new_env path_override
	EXTRA_ENV="SLACK_CLI_DATA_DIR=/elsewhere" run_script
	[ "$CODE" = 1 ] || fail_case "exit $CODE, want 1"
	assert_contains "$ERR" 'SLACK_CLI_DATA_DIR is set'
	[ -z "$(find "$T/home" -mindepth 1)" ] || fail_case "wrote into HOME"
	run_script --purge
	[ "$CODE" = 1 ] || fail_case "--purge alone: exit $CODE, want 1"
	assert_contains "$ERR" '--purge works only with --uninstall'
	rm -rf "$T"
}

test_linux_install_upgrade_uninstall() {
	new_env linux_install
	local h="$T/home" unit
	run_script
	[ "$CODE" = 0 ] || fail_case "install exit $CODE: $ERR"
	unit="$h/.config/systemd/user/slack-cli.service"
	assert_file "$unit"
	assert_contains "$(cat "$unit")" "ExecStart=\"$h/.local/lib/slack-cli/slack-cli\" daemon"
	assert_contains "$(cat "$unit")" "EnvironmentFile=-$h/.config/slack-cli/daemon.env"
	[ "$(readlink "$h/.local/bin/slack-cli")" = "$h/.local/lib/slack-cli/slack-cli" ] || fail_case "link not to the lib binary"
	assert_no_file "$h/.local/lib/slack-cli/assets/VERSION"
	[ "$(stat -c %a "$h/.config/slack-cli/daemon.env")" = 600 ] || fail_case "daemon.env not 0600"
	[ "$(stat -c %a "$h/.config/slack-cli")" = 700 ] || fail_case "config dir not 0700"
	assert_contains "$(calls)" 'systemctl --user daemon-reload'
	assert_contains "$(calls)" 'systemctl --user enable slack-cli.service'
	assert_contains "$(calls)" 'systemctl --user restart slack-cli.service'
	assert_contains "$OUT" 'slack-cli v1 installed'
	assert_contains "$OUT" 'slack-cli auth login <workspace>'
	assert_contains "$OUT" 'loginctl enable-linger'
	assert_contains "$OUT" 'systemctl --user restart slack-cli.service'
	assert_contains "$ERR" '.local/bin is not on PATH'

	CASE=linux_rerun_unchanged
	echo '# mine' >>"$h/.config/slack-cli/daemon.env"
	: >"$T/calls"
	run_script
	[ "$CODE" = 0 ] || fail_case "rerun exit $CODE: $ERR"
	assert_not_contains "$(calls)" 'restart'
	assert_not_contains "$(calls)" 'daemon-reload'
	assert_contains "$(cat "$h/.config/slack-cli/daemon.env")" '# mine'

	CASE=linux_upgrade
	VERSION_UNDER_TEST=v2
	: >"$T/calls"
	run_script
	[ "$CODE" = 0 ] || fail_case "upgrade exit $CODE: $ERR"
	assert_contains "$(calls)" 'systemctl --user restart slack-cli.service'
	assert_contains "$OUT" 'slack-cli v2 installed'
	assert_contains "$OUT" 'systemctl --user stop slack-cli.service && slack-cli vacuum && systemctl --user start slack-cli.service'
	[ "$(cat "$T/state/running")" = v2 ] || fail_case "running $(cat "$T/state/running"), want v2"

	CASE=linux_stale_daemon_restarted
	echo v0 >"$T/state/running"
	: >"$T/calls"
	run_script
	[ "$CODE" = 0 ] || fail_case "exit $CODE: $ERR"
	assert_contains "$OUT" 'daemon v0 is answering; restarting it to run v2'
	[ "$(cat "$T/state/running")" = v2 ] || fail_case "old daemon left serving"

	CASE=linux_uninstall
	mkdir -p "$h/.local/share/slack-cli"
	run_script --uninstall
	[ "$CODE" = 0 ] || fail_case "uninstall exit $CODE: $ERR"
	assert_contains "$(calls)" 'systemctl --user disable --now slack-cli.service'
	assert_no_file "$unit"
	assert_no_file "$h/.local/bin/slack-cli"
	assert_no_file "$h/.local/lib/slack-cli/slack-cli"
	assert_file "$h/.local/lib/slack-cli/paths.json"
	assert_file "$h/.local/share/slack-cli"
	assert_file "$h/.config/slack-cli/daemon.env"
	assert_contains "$OUT" "kept data $h/.local/share/slack-cli and config $h/.config/slack-cli"
	assert_contains "$OUT" '--uninstall --purge'

	CASE=linux_uninstall_purge
	mkdir -p "$T/run/slack-cli" && touch "$T/run/slack-cli/daemon.sock.lock"
	run_script --uninstall --purge
	[ "$CODE" = 0 ] || fail_case "purge exit $CODE: $ERR"
	assert_contains "$OUT" "  $h/.local/share/slack-cli"
	assert_contains "$OUT" "  $h/.config/slack-cli"
	assert_no_file "$h/.local/share/slack-cli"
	assert_no_file "$h/.config/slack-cli"
	assert_no_file "$h/.local/lib/slack-cli"
	assert_no_file "$T/run/slack-cli"
	rm -rf "$T"
}

test_uninstall_keeps_foreign_link() {
	new_env foreign_link
	mkdir -p "$T/home/.local/bin"
	ln -s /opt/other/slack-cli "$T/home/.local/bin/slack-cli"
	run_script --uninstall
	[ "$CODE" = 0 ] || fail_case "exit $CODE: $ERR"
	[ -L "$T/home/.local/bin/slack-cli" ] || fail_case "removed a link that is not ours"
	rm -rf "$T"
}

test_darwin_install_upgrade_uninstall() {
	new_env darwin_install
	OS=Darwin
	local h="$T/home" plist base
	plist="$h/Library/LaunchAgents/com.slack-cli.daemon.plist"
	base="$h/Library/Application Support/slack-cli"
	run_script
	[ "$CODE" = 0 ] || fail_case "install exit $CODE: $ERR"
	assert_file "$plist"
	assert_contains "$(cat "$plist")" "<string>$base/data/daemon.log</string>"
	assert_contains "$(cat "$plist")" "<string>$base/config/daemon.env</string>"
	assert_contains "$(calls)" "launchctl bootstrap gui/$(id -u) $plist"
	assert_contains "$OUT" 'launchctl kickstart -k gui/$(id -u)/com.slack-cli.daemon'
	assert_contains "$ERR" 'untested on a real Mac'
	assert_not_contains "$OUT" 'loginctl'
	assert_not_contains "$(calls)" 'systemctl'

	CASE=darwin_upgrade
	VERSION_UNDER_TEST=v2
	: >"$T/calls"
	run_script
	[ "$CODE" = 0 ] || fail_case "upgrade exit $CODE: $ERR"
	assert_contains "$(calls)" "launchctl kickstart -k gui/$(id -u)/com.slack-cli.daemon"
	assert_not_contains "$(calls)" 'bootstrap'

	CASE=darwin_stopped_agent_started
	: >"$T/state/running"
	: >"$T/calls"
	run_script
	[ "$CODE" = 0 ] || fail_case "rerun exit $CODE: $ERR"
	assert_contains "$(calls)" "launchctl kickstart gui/$(id -u)/com.slack-cli.daemon"
	assert_not_contains "$(calls)" 'kickstart -k'
	[ "$(cat "$T/state/running")" = v2 ] || fail_case "stopped agent left stopped"

	CASE=darwin_survivor_refused
	EXTRA_ENV=STUB_STOP_IGNORED=1 run_script --uninstall --purge
	[ "$CODE" = 1 ] || fail_case "exit $CODE, want 1"
	assert_contains "$ERR" 'still holds'
	assert_file "$base/data"
	assert_file "$h/.local/lib/slack-cli/slack-cli"
	: >"$T/state/running"

	CASE=darwin_uninstall_purge
	run_script --uninstall --purge
	[ "$CODE" = 0 ] || fail_case "purge exit $CODE: $ERR"
	assert_contains "$(calls)" "launchctl bootout gui/$(id -u)/com.slack-cli.daemon"
	assert_no_file "$plist"
	assert_no_file "$base"
	rm -rf "$T"
}

test_xdg_paths_pinned_and_purged() {
	new_env xdg_paths
	local h="$T/home" unit
	unit="$h/.config/systemd/user/slack-cli.service"
	EXTRA_ENV="XDG_DATA_HOME=$T/xdg/data XDG_CONFIG_HOME=$T/xdg/conf" run_script
	[ "$CODE" = 0 ] || fail_case "install exit $CODE: $ERR"
	assert_file "$unit"
	assert_contains "$(cat "$unit")" "Environment=\"SLACK_CLI_DATA_DIR=$T/xdg/data/slack-cli\""
	assert_contains "$(cat "$unit")" "Environment=\"SLACK_CLI_CONFIG_DIR=$T/xdg/conf/slack-cli\""
	assert_contains "$(cat "$unit")" "Environment=\"SLACK_CLI_SOCKET=$T/run/slack-cli/daemon.sock\""
	assert_contains "$(cat "$unit")" "EnvironmentFile=-$T/xdg/conf/slack-cli/daemon.env"
	assert_file "$T/xdg/conf/slack-cli/daemon.env"
	mkdir -p "$T/xdg/data/slack-cli" "$h/.local/share/slack-cli"

	CASE=xdg_uninstall_keeps_record
	run_script --uninstall
	[ "$CODE" = 0 ] || fail_case "uninstall exit $CODE: $ERR"
	assert_contains "$OUT" "kept data $T/xdg/data/slack-cli and config $T/xdg/conf/slack-cli"
	assert_file "$h/.local/lib/slack-cli/paths.json"

	CASE=xdg_later_purge_from_record
	run_script --uninstall --purge
	[ "$CODE" = 0 ] || fail_case "purge exit $CODE: $ERR"
	assert_no_file "$T/xdg/data/slack-cli"
	assert_no_file "$T/xdg/conf/slack-cli"
	assert_file "$h/.local/share/slack-cli"
	assert_no_file "$h/.local/lib/slack-cli"
	rm -rf "$T"
}

test_uninstall_refuses_when_daemon_survives() {
	new_env stop_fails
	local h="$T/home"
	run_script
	[ "$CODE" = 0 ] || fail_case "install exit $CODE: $ERR"
	mkdir -p "$h/.local/share/slack-cli"
	EXTRA_ENV=STUB_STOP_FAILS=1 run_script --uninstall --purge
	[ "$CODE" = 1 ] || fail_case "exit $CODE, want 1"
	assert_contains "$ERR" 'disable --now slack-cli.service failed, so nothing was removed'
	assert_file "$h/.config/systemd/user/slack-cli.service"
	assert_file "$h/.local/lib/slack-cli/slack-cli"
	assert_file "$h/.local/share/slack-cli"

	CASE=stop_ignored
	EXTRA_ENV=STUB_STOP_IGNORED=1 run_script --uninstall --purge
	[ "$CODE" = 1 ] || fail_case "exit $CODE, want 1"
	assert_contains "$ERR" "still holds $T/run/slack-cli/daemon.sock"
	assert_file "$h/.local/lib/slack-cli/slack-cli"
	assert_file "$h/.local/share/slack-cli"
	assert_file "$h/.config/slack-cli"

	CASE=incompatible_survivor
	echo incompatible >"$T/state/running"
	touch "$T/run/slack-cli/daemon.sock.lock"
	EXTRA_ENV=STUB_STOP_IGNORED=1 run_script --uninstall --purge
	[ "$CODE" = 1 ] || fail_case "exit $CODE, want 1"
	assert_contains "$ERR" 'still holds'
	assert_file "$h/.local/lib/slack-cli/slack-cli"
	assert_file "$h/.config/systemd/user/slack-cli.service"
	assert_file "$h/.local/share/slack-cli"
	assert_file "$T/run/slack-cli/daemon.sock.lock"

	CASE=stale_socket_is_gone
	: >"$T/state/running"
	[ -S "$T/run/slack-cli/daemon.sock" ] || fail_case "stale socket missing before purge"
	EXTRA_ENV=STUB_STOP_IGNORED=1 run_script --uninstall --purge
	[ "$CODE" = 0 ] || fail_case "exit $CODE: $ERR"
	assert_no_file "$h/.local/share/slack-cli"
	assert_no_file "$T/run/slack-cli"
	rm -rf "$T"
}

test_health_wait_follows_the_service() {
	new_env dead_daemon_fails_at_once
	local started
	started=$SECONDS
	EXTRA_ENV=STUB_START_DEAD=1 run_script
	[ "$CODE" = 1 ] || fail_case "exit $CODE, want 1"
	assert_contains "$ERR" 'the daemon is not running; read its log'
	[ $((SECONDS - started)) -lt 2 ] || fail_case "waited the whole deadline for a dead daemon"

	CASE=silent_daemon_waits_the_deadline
	EXTRA_ENV=STUB_START_SILENT=1 run_script
	[ "$CODE" = 1 ] || fail_case "exit $CODE, want 1"
	assert_contains "$ERR" 'the daemon is running but did not answer within 2s'
	rm -rf "$T"
}

if [ "${BASH_SOURCE[0]}" != "$0" ]; then return; fi

for t in $(declare -F | awk '{print $3}' | grep '^test_'); do
	"$t"
done
if [ "$FAILED" = 0 ]; then
	echo "install tests: ok"
else
	echo "install tests: FAILED" >&2
	exit 1
fi
