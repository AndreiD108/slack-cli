# Pure helpers for install.sh: logging, platform detection, service file
# rendering, and the `slack-cli paths` document. Sourced, never run.

log() { printf '[install] %s\n' "$*"; }
warn() { printf '[install] WARN: %s\n' "$*" >&2; }
fail() {
	printf '[install] ERROR: %s\n' "$*" >&2
	exit 1
}

# --- platform -----------------------------------------------------------

# detect_platform prints linux, wsl, or darwin.
detect_platform() {
	case "$(uname -s)" in
	Darwin) echo darwin ;;
	Linux)
		if [ -e "$PROC_ROOT/sys/fs/binfmt_misc/WSLInterop" ] ||
			grep -qi microsoft "$PROC_ROOT/sys/kernel/osrelease" 2>/dev/null; then
			echo wsl
		else
			echo linux
		fi
		;;
	*) fail "unsupported platform $(uname -s); slack-cli supports Linux, WSL, and macOS" ;;
	esac
}

pid1_is_systemd() {
	[ "$(cat "$PROC_ROOT/1/comm" 2>/dev/null)" = systemd ]
}

wsl_systemd_fix() {
	cat >&2 <<'EOF'
[install] ERROR: WSL is running without systemd, which the slack-cli service needs.
Fix:
  1. Add these lines to /etc/wsl.conf (sudo editor /etc/wsl.conf):
       [boot]
       systemd=true
  2. In Windows, run: wsl.exe --shutdown
  3. Reopen the WSL shell and rerun scripts/install/install.sh
Nothing was installed.
EOF
	exit 1
}

# --- rendering (pure) ---------------------------------------------------

# fill <text> <placeholder> <value>
fill() { printf '%s' "${1//$2/"$3"}"; }

systemd_quoted() {
	local v=${1//\\/\\\\}
	v=${v//\"/\\\"}
	v=${v//%/%%}
	printf '%s' "${v//\$/\$\$}"
}

# Replacements are quoted: bash 5.2 expands an unquoted & to the match.
xml_escaped() {
	local v=${1//&/"&amp;"}
	v=${v//</"&lt;"}
	printf '%s' "${v//>/"&gt;"}"
}

# render_unit <template> <binary> <env file> <socket> <data dir> <config dir>
# Paths never hold '"' or '\' (resolve_paths refuses them); '%' is a specifier.
render_unit() {
	local t
	t=$(cat "$1")
	t=$(fill "$t" @BINARY@ "$(systemd_quoted "$2")")
	t=$(fill "$t" @ENV_FILE@ "${3//%/%%}")
	t=$(fill "$t" @SOCKET@ "${4//%/%%}")
	t=$(fill "$t" @DATA_DIR@ "${5//%/%%}")
	fill "$t" @CONFIG_DIR@ "${6//%/%%}"
	echo
}

# render_plist <template> <binary> <env file> <log file> <socket> <data dir> <config dir>
render_plist() {
	local t
	t=$(cat "$1")
	t=$(fill "$t" @BINARY@ "$(xml_escaped "$2")")
	t=$(fill "$t" @ENV_FILE@ "$(xml_escaped "$3")")
	t=$(fill "$t" @LOG_FILE@ "$(xml_escaped "$4")")
	t=$(fill "$t" @SOCKET@ "$(xml_escaped "$5")")
	t=$(fill "$t" @DATA_DIR@ "$(xml_escaped "$6")")
	fill "$t" @CONFIG_DIR@ "$(xml_escaped "$7")"
	echo
}

# --- paths ----------------------------------------------------------------

# json_field <json> <key>: a string field of a flat slack-cli document.
json_field() {
	printf '%s\n' "$1" | sed -n "s/.*\"$2\":\"\\([^\"]*\\)\".*/\\1/p"
}

# parse_paths <paths document> sets PATHS_DOC, SOCKET, DATA_DIR, CONFIG_DIR, ENV_FILE, LOG_FILE.
parse_paths() {
	local doc=$1
	PATHS_DOC=$doc
	case "$doc" in *\\*) fail "a slack-cli path contains characters this script cannot handle: $doc" ;; esac
	SOCKET=$(json_field "$doc" socket)
	DATA_DIR=$(json_field "$doc" data_dir)
	CONFIG_DIR=$(json_field "$doc" config_dir)
	[ -n "$SOCKET" ] && [ -n "$DATA_DIR" ] && [ -n "$CONFIG_DIR" ] ||
		fail "cannot read paths from \`slack-cli paths\`: $doc"
	ENV_FILE="$CONFIG_DIR/daemon.env"
	LOG_FILE="$DATA_DIR/daemon.log"
}
