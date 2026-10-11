#!/usr/bin/env bash
# Builds slack-cli, links it onto PATH, and runs the daemon as a user service.
# Sourcing this file defines its functions without running main.
set -euo pipefail

usage() {
	cat <<'EOF'
Usage: scripts/install/install.sh [--uninstall [--purge]]

Builds slack-cli from this repository, links it onto your PATH, and runs its
daemon as a user service that starts at login. Rerun it to upgrade: it
rebuilds and restarts the service when the binary or the service changed.

Prerequisites: the Go toolchain (go.mod's version or newer) on PATH. Linux and
WSL need a systemd user session; WSL needs systemd enabled in /etc/wsl.conf
(the script checks and prints the fix). macOS uses launchd; that branch is
untested on a real Mac.

Installs:
  ~/.local/lib/slack-cli/slack-cli      the binary
  ~/.local/bin/slack-cli                a link to it
  Linux/WSL: ~/.config/systemd/user/slack-cli.service   (systemctl --user)
  macOS:     ~/Library/LaunchAgents/com.slack-cli.daemon.plist (launchctl)
  <config dir>/daemon.env               optional daemon settings, created
                                        commented out if absent, never replaced

Optional semantic search (vector addon): set SLACK_CLI_VECTOR_DSN (a Postgres
database with pgvector >= 0.8 that you create, e.g. CREATE DATABASE slackcli)
and, if not the default socket path, SLACK_CLI_EMBED_SOCKET in daemon.env, then
restart the service. Without them search is keyword-only. The vector size is
detected from the local embedder (supported range 64–4000).
Model or dimension changes discard old vectors and rebuild from the local archive;
no manual database migration is needed. Keyword search stays available during rebuilds.

The script never logs in to Slack. After installing, run
`slack-cli auth login <workspace>` in a human terminal if you have no login yet.
It opens an installed Chromium browser in a temporary profile; --manual keeps
cookie entry hidden when GUI or SSO restrictions prevent guided login.
Service health does not mean the archive is ready. Check progress with
`slack-cli sync status --pretty` after login.

  --uninstall   stop and remove the service, the binary, and the link;
                keeps the archive, the login registry, and logs
  --purge       with --uninstall: also delete the data and configuration
                directories (the archive and the login registry), after
                printing them
  -h, --help    this text
EOF
}

REPO_ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
# shellcheck source=common.sh
. "$REPO_ROOT/scripts/install/common.sh"
UNITS_DIR="$REPO_ROOT/scripts/install/units"
PROC_ROOT="${SLACK_CLI_INSTALL_PROC:-/proc}"
HEALTH_SECONDS="${SLACK_CLI_INSTALL_HEALTH_SECONDS:-900}"
SYSTEMD_UNIT=slack-cli.service
LAUNCHD_LABEL=com.slack-cli.daemon

LIB_DIR="$HOME/.local/lib/slack-cli"
LIB_BIN="$LIB_DIR/slack-cli"
LINK_DIR="$HOME/.local/bin"
LINK="$LINK_DIR/slack-cli"
PATHS_FILE="$LIB_DIR/paths.json"
LAUNCHD_DIR="$HOME/Library/LaunchAgents"

# refuse_path_overrides <why>: the service never sees this shell's overrides.
refuse_path_overrides() {
	local v
	for v in SLACK_CLI_SOCKET SLACK_CLI_DATA_DIR SLACK_CLI_CONFIG_DIR; do
		if [ -n "${!v:-}" ]; then
			fail "$v is set in this shell, but $1; unset it and rerun"
		fi
	done
}

# preflight checks everything an install needs before it writes anything.
preflight() {
	local platform=$1
	refuse_path_overrides "the service would pin it while CLIs in other shells resolve the defaults"
	command -v go >/dev/null 2>&1 || fail "the Go toolchain is not on PATH; install it from https://go.dev/dl and rerun"
	if [ -e "$LINK" ] && [ ! -L "$LINK" ]; then
		fail "$LINK exists and is not a link; move it aside and rerun"
	fi
	case "$platform" in
	wsl) pid1_is_systemd || wsl_systemd_fix ;;
	linux)
		command -v systemctl >/dev/null 2>&1 || fail "systemctl not found; slack-cli's service needs systemd"
		pid1_is_systemd || fail "systemd is not PID 1 here; slack-cli's service needs a systemd user session"
		;;
	darwin) command -v launchctl >/dev/null 2>&1 || fail "launchctl not found" ;;
	esac
	if [ "$platform" != darwin ]; then
		case "${XDG_RUNTIME_DIR:-}" in
		/*) ;;
		*) fail "XDG_RUNTIME_DIR is not set; run the script from a login session (not sudo or su), where systemd sets it" ;;
		esac
		systemctl --user show-environment >/dev/null 2>&1 ||
			fail "cannot reach the systemd user manager (systemctl --user); log in normally and rerun"
	fi
}

# resolve_paths <binary> sets the paths from `slack-cli paths` in this shell.
resolve_paths() {
	local doc
	doc=$("$1" paths) || fail "\`slack-cli paths\` failed; see the error above"
	parse_paths "$doc"
}

build_version() {
	git -C "$REPO_ROOT" describe --tags --always --dirty 2>/dev/null || echo dev
}

# build <out> builds the binary the way the Makefile does.
build() {
	log "building slack-cli $VERSION"
	(cd "$REPO_ROOT" && CGO_ENABLED=0 go build -mod=vendor -trimpath \
		-ldflags "-X main.version=$VERSION" -o "$1" ./cmd/slack-cli) ||
		fail "go build failed; see the compiler output above"
}

# --- install steps --------------------------------------------------------

# install_binary <built> sets BINARY_CHANGED.
install_binary() {
	mkdir -p "$LIB_DIR"
	if [ -f "$LIB_BIN" ] && cmp -s "$1" "$LIB_BIN"; then
		BINARY_CHANGED=0
		return
	fi
	cp "$1" "$LIB_BIN.new"
	chmod 755 "$LIB_BIN.new"
	mv -f "$LIB_BIN.new" "$LIB_BIN"
	BINARY_CHANGED=1
}

link_binary() {
	mkdir -p "$LINK_DIR"
	ln -sfn "$LIB_BIN" "$LINK"
	case ":$PATH:" in
	*":$LINK_DIR:"*) ;;
	*) warn "$LINK_DIR is not on PATH; add it in your shell profile: export PATH=\"$LINK_DIR:\$PATH\"" ;;
	esac
}

write_env_file() {
	[ -d "$CONFIG_DIR" ] || mkdir -p -m 700 "$CONFIG_DIR"
	[ -e "$ENV_FILE" ] && return
	(umask 077 && cat >"$ENV_FILE") <<'EOF'
# slack-cli daemon settings, read by the service when it starts. Set a value
# by removing its leading '#', single-quote values with special characters,
# then restart the service (the command is in install.sh's final output).

# Vector addon (optional semantic search). The Postgres database must exist
# and have pgvector >= 0.8, e.g. CREATE DATABASE slackcli; the daemon creates
# its tables. The embedder socket defaults to:
# $XDG_RUNTIME_DIR/waysearch/embed.sock
#SLACK_CLI_VECTOR_DSN='postgres://user:password@127.0.0.1:5432/slackcli'
#SLACK_CLI_EMBED_SOCKET='/run/user/1000/waysearch/embed.sock'
# Vector size is detected automatically (64–4000 values).
# Model or size changes rebuild vectors from the archive automatically.

# Per-file upload cap in MB (default 100).
#SLACK_CLI_UPLOAD_LIMIT_MB=100
EOF
}

# replace_if_changed <rendered> <target>: returns 0 when the file changed.
replace_if_changed() {
	if [ -f "$2" ] && cmp -s "$1" "$2"; then
		return 1
	fi
	mkdir -p "$(dirname "$2")"
	cp "$1" "$2.new"
	chmod 644 "$2.new"
	mv -f "$2.new" "$2"
}

# systemd_dir is where the user manager looks for units: its own
# XDG_CONFIG_HOME, which this shell's may not match.
systemd_dir() {
	local conf
	conf=$(systemctl --user show-environment 2>/dev/null | sed -n 's/^XDG_CONFIG_HOME=//p')
	case "$conf" in /*) ;; *) conf="$HOME/.config" ;; esac
	echo "$conf/systemd/user"
}

install_systemd() {
	local rendered="$WORK/$SYSTEMD_UNIT" changed=$BINARY_CHANGED
	render_unit "$UNITS_DIR/slack-cli.service.tmpl" "$LIB_BIN" "$ENV_FILE" "$SOCKET" "$DATA_DIR" "$CONFIG_DIR" >"$rendered"
	if replace_if_changed "$rendered" "$SYSTEMD_DIR/$SYSTEMD_UNIT"; then
		systemctl --user daemon-reload
		changed=1
	fi
	systemctl --user enable "$SYSTEMD_UNIT" >/dev/null 2>&1 || fail "systemctl --user enable $SYSTEMD_UNIT failed"
	if systemctl --user is-failed --quiet "$SYSTEMD_UNIT"; then
		systemctl --user reset-failed "$SYSTEMD_UNIT"
	fi
	if [ "$changed" = 1 ] || ! systemctl --user is-active --quiet "$SYSTEMD_UNIT"; then
		service_restart
	fi
}

launchd_domain() { echo "gui/$(id -u)"; }

install_launchd() {
	local rendered="$WORK/$LAUNCHD_LABEL.plist" plist="$LAUNCHD_DIR/$LAUNCHD_LABEL.plist" domain
	domain=$(launchd_domain)
	[ -d "$DATA_DIR" ] || mkdir -p -m 700 "$DATA_DIR"
	render_plist "$UNITS_DIR/$LAUNCHD_LABEL.plist.tmpl" "$LIB_BIN" "$ENV_FILE" "$LOG_FILE" \
		"$SOCKET" "$DATA_DIR" "$CONFIG_DIR" >"$rendered"
	if replace_if_changed "$rendered" "$plist" || ! launchctl print "$domain/$LAUNCHD_LABEL" >/dev/null 2>&1; then
		launchctl bootout "$domain/$LAUNCHD_LABEL" >/dev/null 2>&1 || true
		launchctl bootstrap "$domain" "$plist" || fail "launchctl bootstrap $domain $plist failed"
	elif [ "$BINARY_CHANGED" = 1 ]; then
		service_restart
	else
		# Loaded but possibly stopped; kickstart without -k starts it and leaves a running one alone.
		launchctl kickstart "$domain/$LAUNCHD_LABEL" || fail "launchctl kickstart $domain/$LAUNCHD_LABEL failed"
	fi
}

service_restart() {
	if [ "$PLATFORM" = darwin ]; then
		launchctl kickstart -k "$(launchd_domain)/$LAUNCHD_LABEL" || fail "launchctl kickstart failed"
	else
		systemctl --user restart "$SYSTEMD_UNIT" || fail "systemctl --user restart $SYSTEMD_UNIT failed; see: $(log_command)"
	fi
}

restart_command() {
	if [ "$PLATFORM" = darwin ]; then
		echo "launchctl kickstart -k gui/\$(id -u)/$LAUNCHD_LABEL"
	else
		echo "systemctl --user restart $SYSTEMD_UNIT"
	fi
}

log_command() {
	if [ "$PLATFORM" = darwin ]; then
		echo "tail -n 50 \"$LOG_FILE\""
	else
		echo "journalctl --user -u $SYSTEMD_UNIT -n 50"
	fi
}

stop_command() {
	if [ "$PLATFORM" = darwin ]; then
		echo "launchctl bootout gui/\$(id -u)/$LAUNCHD_LABEL"
	else
		echo "systemctl --user stop $SYSTEMD_UNIT"
	fi
}

start_command() {
	if [ "$PLATFORM" = darwin ]; then
		echo "launchctl bootstrap gui/\$(id -u) $LAUNCHD_DIR/$LAUNCHD_LABEL.plist"
	else
		echo "systemctl --user start $SYSTEMD_UNIT"
	fi
}

# service_alive: the service manager still runs the daemon (a silent one is migrating).
service_alive() {
	if [ "$PLATFORM" = darwin ]; then
		launchctl print "$(launchd_domain)/$LAUNCHD_LABEL" >/dev/null 2>&1
	else
		systemctl --user is-active --quiet "$SYSTEMD_UNIT"
	fi
}

# wait_health polls `slack-cli health` until it answers; sets RUNNING_VERSION. A daemon that
# is alive but silent is migrating the archive, which can take minutes on a big one: keep
# waiting up to HEALTH_SECONDS and say so; a dead one fails at once.
wait_health() {
	local start=$SECONDS deadline=$((SECONDS + HEALTH_SECONDS)) told=0 doc
	while :; do
		if doc=$(SLACK_CLI_SOCKET="$SOCKET" "$LIB_BIN" health 2>"$WORK/health.err"); then
			RUNNING_VERSION=$(json_field "$doc" version)
			HEALTH_DOC=$doc
			return 0
		fi
		if ! service_alive; then
			cat "$WORK/health.err" >&2
			fail "the daemon is not running; read its log: $(log_command)"
		fi
		[ "$SECONDS" -lt "$deadline" ] || break
		if [ $((SECONDS - start)) -ge $((told + 30)) ]; then
			told=$((SECONDS - start))
			log "the daemon is still starting after ${told}s (an archive migration can take minutes); follow it with: $(log_command)"
		fi
		sleep 1
	done
	cat "$WORK/health.err" >&2
	fail "the daemon is running but did not answer within ${HEALTH_SECONDS}s; read its log: $(log_command)"
}

# ensure_current restarts once if the answering daemon is another build.
ensure_current() {
	wait_health
	[ "$RUNNING_VERSION" = "$VERSION" ] && return
	log "daemon $RUNNING_VERSION is answering; restarting it to run $VERSION"
	service_restart
	sleep 1
	wait_health
	[ "$RUNNING_VERSION" = "$VERSION" ] ||
		fail "a slack-cli daemon of version $RUNNING_VERSION still holds $SOCKET; it is not the service. Stop it and rerun"
}

summary() {
	local service_file
	if [ "$PLATFORM" = darwin ]; then
		service_file="$LAUNCHD_DIR/$LAUNCHD_LABEL.plist (launchd agent, loaded)"
	else
		service_file="$SYSTEMD_DIR/$SYSTEMD_UNIT (systemd user unit, enabled)"
	fi
	log "slack-cli $VERSION installed; the daemon is running"
	log "  binary    $LIB_BIN, linked from $LINK"
	log "  service   $service_file"
	log "  socket    $SOCKET"
	log "  data      $DATA_DIR"
	log "  config    $CONFIG_DIR"
	log "  settings  $ENV_FILE"
	log "  logs      $(log_command)"
	log "  health    $HEALTH_DOC"
	log "service health is separate from Slack login and archive readiness"
	log "next steps:"
	log "  - after login, check archive progress: slack-cli sync status --pretty"
	if "$LIB_BIN" auth list 2>/dev/null | grep -q '"logins":\[\]'; then
		log "  - log in: slack-cli auth login <workspace>   (e.g. myteam.slack.com)"
	fi
	if [ "$PLATFORM" != darwin ] && ! loginctl show-user "$(id -un)" -p Linger 2>/dev/null | grep -q '=yes'; then
		log "  - keep the daemon syncing after you log out (this script does not run it):"
		log "      loginctl enable-linger $(id -un)"
	fi
	local skill="$REPO_ROOT/skills/slack-cli" target="$HOME/.claude/skills/slack-cli"
	if [ -f "$skill/SKILL.md" ] && [ ! -e "$target" ]; then
		log "  - give agents the companion skill: ln -s \"$skill\" \"$target\""
	fi
	log "  - optional semantic search: set the vector settings in $ENV_FILE, then: $(restart_command)"
	log "  - when the log says a migration freed space, return it with the daemon stopped (needs free space of the archive's size):"
	log "      $(stop_command) && slack-cli vacuum && $(start_command)"
	log "  - upgrade: rerun scripts/install/install.sh; remove: scripts/install/install.sh --uninstall"
	if [ "$PLATFORM" = darwin ]; then
		warn "the macOS install path is untested on a real Mac; report anything above that failed"
	fi
}

do_install() {
	preflight "$PLATFORM"
	VERSION=$(build_version)
	build "$WORK/slack-cli"
	resolve_paths "$WORK/slack-cli"
	install_binary "$WORK/slack-cli"
	printf '%s\n' "$PATHS_DOC" >"$PATHS_FILE"
	link_binary
	write_env_file
	if [ "$PLATFORM" = darwin ]; then
		install_launchd
	else
		SYSTEMD_DIR=$(systemd_dir)
		install_systemd
	fi
	ensure_current
	summary
}

# --- uninstall ------------------------------------------------------------

# stop_service stops the daemon; a failed systemd stop ends the uninstall.
stop_service() {
	if [ "$PLATFORM" = darwin ]; then
		# Fails when the agent is not loaded; wait_stopped catches a survivor.
		launchctl bootout "$(launchd_domain)/$LAUNCHD_LABEL" >/dev/null 2>&1 || true
		return
	fi
	SYSTEMD_DIR=$(systemd_dir)
	[ -e "$SYSTEMD_DIR/$SYSTEMD_UNIT" ] || return 0
	systemctl --user disable --now "$SYSTEMD_UNIT" >/dev/null 2>&1 ||
		fail "systemctl --user disable --now $SYSTEMD_UNIT failed, so nothing was removed; see: $(log_command)"
}

# daemon_gone <binary>: the socket is absent or refuses connections. Any
# other health failure (another protocol, a timeout) may be a live daemon.
daemon_gone() {
	[ -S "$SOCKET" ] || return 0
	SLACK_CLI_SOCKET="$SOCKET" "$1" health >/dev/null 2>"$WORK/stop.err" && return 1
	grep -q '"message":"the slack-cli daemon is not running"' "$WORK/stop.err"
}

# wait_stopped <binary>: refuses to go on while a daemon may hold SOCKET.
wait_stopped() {
	local deadline=$((SECONDS + HEALTH_SECONDS))
	until daemon_gone "$1"; do
		[ "$SECONDS" -lt "$deadline" ] ||
			fail "a slack-cli daemon still holds $SOCKET after the service stopped; stop it (pkill -x slack-cli) and rerun. The binary and data are untouched"
		sleep 1
	done
}

remove_service_files() {
	if [ "$PLATFORM" = darwin ]; then
		rm -f "$LAUNCHD_DIR/$LAUNCHD_LABEL.plist"
		log "removed the launchd agent $LAUNCHD_LABEL"
		return
	fi
	if [ -e "$SYSTEMD_DIR/$SYSTEMD_UNIT" ]; then
		rm -f "$SYSTEMD_DIR/$SYSTEMD_UNIT"
		systemctl --user daemon-reload >/dev/null 2>&1 || true
		systemctl --user reset-failed "$SYSTEMD_UNIT" >/dev/null 2>&1 || true
	fi
	log "removed the systemd user unit $SYSTEMD_UNIT"
}

# purge_dir <dir>: deletes one slack-cli directory, refusing anything else.
purge_dir() {
	case "$1" in
	*/slack-cli | */slack-cli/data | */slack-cli/config) ;;
	*) fail "refusing to delete $1: not a slack-cli directory" ;;
	esac
	rm -rf "$1"
}

# do_uninstall takes paths from the install's record, else from this shell.
do_uninstall() {
	local bin=""
	[ ! -x "$LIB_BIN" ] || bin=$LIB_BIN
	if [ -z "$bin" ] && [ "$PURGE" = 1 ]; then
		command -v go >/dev/null 2>&1 || fail "--purge needs the installed binary or the Go toolchain to find the directories"
		VERSION=$(build_version)
		build "$WORK/slack-cli"
		bin="$WORK/slack-cli"
	fi
	if [ -f "$PATHS_FILE" ]; then
		parse_paths "$(cat "$PATHS_FILE")"
	elif [ -n "$bin" ]; then
		[ "$PURGE" = 0 ] || refuse_path_overrides "--purge must delete the service's directories"
		resolve_paths "$bin"
	fi
	stop_service
	[ -z "$bin" ] || [ -z "${SOCKET:-}" ] || wait_stopped "$bin"
	remove_service_files
	if [ -L "$LINK" ] && [ "$(readlink "$LINK")" = "$LIB_BIN" ]; then
		rm -f "$LINK"
	fi
	rm -f "$LIB_BIN" "$LIB_BIN.new"
	log "removed $LIB_BIN and the link $LINK"
	if [ "$PURGE" = 0 ]; then
		# The path record stays with the data so a later --purge finds the right directories.
		if [ -n "${DATA_DIR:-}" ]; then
			log "kept data $DATA_DIR and config $CONFIG_DIR; delete them with --uninstall --purge"
		else
			log "kept the data and configuration directories; delete them with --uninstall --purge"
		fi
		return
	fi
	log "deleting the archive, the login registry, settings, and logs:"
	log "  $DATA_DIR"
	log "  $CONFIG_DIR"
	purge_dir "$DATA_DIR"
	purge_dir "$CONFIG_DIR"
	rm -f "$SOCKET" "$SOCKET.lock" "$PATHS_FILE"
	rmdir "$(dirname "$SOCKET")" "$LIB_DIR" 2>/dev/null || true
	log "purged"
}

main() {
	local uninstall=0
	PURGE=0
	while [ $# -gt 0 ]; do
		case "$1" in
		--uninstall) uninstall=1 ;;
		--purge) PURGE=1 ;;
		-h | --help)
			usage
			exit 0
			;;
		*) fail "unknown argument: $1 (see --help)" ;;
		esac
		shift
	done
	[ "$PURGE" = 0 ] || [ "$uninstall" = 1 ] || fail "--purge works only with --uninstall"
	PLATFORM=$(detect_platform)
	WORK=$(mktemp -d)
	trap 'rm -rf "$WORK"' EXIT
	if [ "$uninstall" = 1 ]; then do_uninstall; else do_install; fi
}

if [ "${BASH_SOURCE[0]}" = "$0" ]; then
	main "$@"
fi
