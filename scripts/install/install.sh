#!/usr/bin/env bash
# Standalone entrypoint; release helpers run only after checksum verification.
set -euo pipefail

usage() {
	cat <<'EOF'
Usage: bash install.sh [--version <tag>] [--install-skill claude]
       bash scripts/install/install.sh --source [--install-skill claude]
       bash install.sh --uninstall [--purge]

Downloads a versioned binary, checks SHA-256, and installs a user service.
No Go or checkout is needed. Rerun to upgrade. --source builds the checkout
with its vendored Go dependencies instead. --version defaults to the latest
GitHub release. No release is created by this script.

Requires bash, curl, tar, and sha256sum or shasum. Linux/WSL needs a systemd
user session; macOS uses launchd. macOS and WSL native installs are unverified.
The binary is installed in ~/.local/lib/slack-cli and linked from ~/.local/bin.
--install-skill claude opts into ~/.claude/skills/slack-cli, backed by a stable
installed copy. Unrelated skills are never replaced. Owned skills upgrade
with the binary even when this option is omitted on later runs.

--uninstall removes the service, binary, and owned skill link; keeps the
archive, registry, logs, and uninstall assets. --purge also deletes the
recorded data/config directories and retained installer assets.

After install, run `slack-cli auth login <workspace>` in a human terminal.
Login asks whether to open a temporary Chromium browser or paste a cookie
from an existing browser. Choose cookie entry for headless or managed browsers.
Check archive progress with `slack-cli sync status --pretty`.
Keyword search needs no external service. Optional semantic search needs a
local embedder and a Postgres database with pgvector >= 0.8; configure
SLACK_CLI_VECTOR_DSN and SLACK_CLI_EMBED_SOCKET in the installed daemon.env.
EOF
}

fail() { printf '[install] ERROR: %s\n' "$*" >&2; exit 1; }

# This is the single repository/version resolution seam, also used by fixtures.
RELEASES_URL=${SLACK_CLI_RELEASES_URL:-https://github.com/AndreiD108/slack-cli/releases}
SOURCE=0 UNINSTALL=0 PURGE=0 INSTALL_SKILL="" VERSION=""
SCRIPT_DIR=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)

fetch() {
	curl --fail --silent --show-error --location --proto '=https' --proto-redir '=https' \
		--connect-timeout 20 --max-time 300 "$1" -o "$2" ||
		fail "download failed; installation unchanged. Check the release URL and retry: $1"
}

validate_version() {
	[[ "$VERSION" =~ ^v[0-9]+\.[0-9]+\.[0-9]+([.-][A-Za-z0-9.-]+)?$ ]] ||
		fail "invalid release tag; use a version such as v1.2.3"
}

prepare_release() {
	local os arch name expected actual
	command -v curl >/dev/null || fail "install curl and retry"
	command -v tar >/dev/null || fail "install tar and retry"
	if command -v sha256sum >/dev/null; then HASH=(sha256sum); elif command -v shasum >/dev/null; then
		HASH=(shasum -a 256)
	else fail "install sha256sum or shasum and retry"; fi
	case "$(uname -s)" in Linux) os=linux ;; Darwin) os=darwin ;; *) fail "unsupported OS; use Linux or macOS" ;; esac
	case "$(uname -m)" in x86_64|amd64) arch=amd64 ;; aarch64|arm64) arch=arm64 ;; *) fail "unsupported architecture; use amd64 or arm64" ;; esac
	if [ -z "$VERSION" ]; then
		fetch "$RELEASES_URL/latest/download/VERSION" "$WORK/VERSION"
		VERSION=$(cat "$WORK/VERSION")
	fi
	validate_version
	name="slack-cli_${VERSION}_${os}_${arch}.tar.gz"
	fetch "$RELEASES_URL/download/$VERSION/SHA256SUMS" "$WORK/SHA256SUMS"
	fetch "$RELEASES_URL/download/$VERSION/$name" "$WORK/$name"
	expected=$(awk -v name="$name" '$2 == name {print $1}' "$WORK/SHA256SUMS")
	[[ "$expected" =~ ^[0-9a-f]{64}$ ]] || fail "missing or invalid checksum for $name; retry with a valid release"
	actual=$("${HASH[@]}" "$WORK/$name"); actual=${actual%% *}
	[ "$actual" = "$expected" ] || fail "checksum mismatch; installation unchanged. Download the release again"
	ASSET_ROOT="$WORK/release"
	mkdir "$ASSET_ROOT"
	tar -xzf "$WORK/$name" -C "$ASSET_ROOT"
	[ "$(cat "$ASSET_ROOT/VERSION")" = "$VERSION" ] || fail "archive version differs from selected tag; use a valid release"
	INPUT_BIN="$ASSET_ROOT/slack-cli"
	[ -x "$INPUT_BIN" ] || fail "archive has no executable slack-cli; use a valid release"
}

main() {
	while [ $# -gt 0 ]; do
		case "$1" in
		--source) SOURCE=1 ;;
		--uninstall) UNINSTALL=1 ;;
		--purge) PURGE=1 ;;
		--version|--install-skill)
			[ $# -ge 2 ] || fail "$1 needs a value; see --help"
			if [ "$1" = --version ]; then VERSION=$2; validate_version; else
				[ "$2" = claude ] || fail "supported skill target: claude"
				INSTALL_SKILL=$2
			fi
			shift ;;
		-h|--help) usage; return ;;
		*) fail "unknown argument: $1 (see --help)" ;;
		esac
		shift
	done
	[ "$PURGE" = 0 ] || [ "$UNINSTALL" = 1 ] || fail "--purge works only with --uninstall"
	[ "$SOURCE" = 0 ] || [ -z "$VERSION" ] || fail "--source cannot use --version"
	[ "$UNINSTALL" = 0 ] || { [ -z "$VERSION$INSTALL_SKILL" ] && [ "$SOURCE" = 0 ]; } || fail "--uninstall cannot use install options"
	WORK=$(mktemp -d)
	trap 'rm -rf "$WORK"' EXIT
	if [ "$UNINSTALL" = 1 ]; then
		ASSET_ROOT="$HOME/.local/lib/slack-cli/assets"
		if [ ! -f "$ASSET_ROOT/scripts/install/run.sh" ]; then
			ASSET_ROOT=$(cd "$SCRIPT_DIR/../.." && pwd)
		fi
	elif [ "$SOURCE" = 1 ]; then
		ASSET_ROOT=$(cd "$SCRIPT_DIR/../.." && pwd)
		[ -f "$ASSET_ROOT/go.mod" ] || fail "--source requires a repository checkout; omit it to download a release"
		command -v go >/dev/null || fail "--source needs Go; install it or omit --source"
	else
		prepare_release
	fi
	REPO_ROOT=$ASSET_ROOT
	UNITS_DIR="$ASSET_ROOT/scripts/install/units"
	[ -f "$ASSET_ROOT/scripts/install/run.sh" ] || fail "installer assets missing; rerun the downloaded installer to repair them"
	. "$ASSET_ROOT/scripts/install/common.sh"
	. "$ASSET_ROOT/scripts/install/assets.sh"
	. "$ASSET_ROOT/scripts/install/run.sh"
	PLATFORM=$(detect_platform)
	if [ "$UNINSTALL" = 1 ]; then do_uninstall; else do_install; fi
}

if [ "${BASH_SOURCE[0]}" = "$0" ]; then main "$@"; fi
