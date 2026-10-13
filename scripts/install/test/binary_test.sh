#!/usr/bin/env bash
# Binary installs use only local release fixtures and service stubs.
set -uo pipefail
. "$(dirname "${BASH_SOURCE[0]}")/install_test.sh"
ORIGINAL_SCRIPT=$SCRIPT
ROOT=$(cd "$HERE/../../.." && pwd)

fixture() {
	local version=$1 os=$2 arch=$3 package="$T/package" dir="$T/releases/$1"
	mkdir -p "$package/scripts/install" "$package/skills" "$package/LEGAL" "$dir" "$T/releases/latest"
	cp "$ROOT/scripts/install/"*.sh "$package/scripts/install/"
	cp -R "$UNITS" "$package/scripts/install/"
	cp -R "$ROOT/skills/slack-cli" "$package/skills/"
	cp "$ROOT/LICENSE" "$ROOT/THIRD_PARTY_NOTICES.md" "$package/"
	printf 'Synthetic notice fixture\n' >"$package/LEGAL/LICENSE"
	sed "s/@VERSION@/$version/" "$STUBS/fake-slack-cli" >"$package/slack-cli"
	chmod +x "$package/slack-cli"
	printf '%s\n' "$version" >"$package/VERSION"
	cp "$package/VERSION" "$T/releases/latest/VERSION"
	cp "$ORIGINAL_SCRIPT" "$T/releases/latest/install.sh"
	local name="slack-cli_${version}_${os}_${arch}.tar.gz"
	tar -czf "$dir/$name" -C "$package" .
	(cd "$dir" && sha256sum "$name") >"$dir/SHA256SUMS"
}

binary_env() {
	new_env "$1"
	SOURCE_ARG=" "
	mkdir -p "$T/empty"
	cp "$ORIGINAL_SCRIPT" "$T/empty/install.sh"
	SCRIPT="$T/empty/install.sh"
	EXTRA_ENV="SLACK_CLI_RELEASES_URL=https://fixture.invalid/releases STUB_RELEASES=$T/releases STUB_NO_GO=1"
}

binary_upgrade() {
	binary_env binary_install_no_checkout
	fixture v1.2.3 linux amd64
	rm "$SCRIPT"
	(cd "$T/empty" && STUB_LOG="$T/calls" STUB_RELEASES="$T/releases" "$STUBS/curl" \
		--fail --silent --show-error --location --proto '=https' --proto-redir '=https' \
		https://fixture.invalid/releases/latest/download/install.sh -o install.sh) || fail_case 'README download failed'
	RUN_CWD="$T/empty" run_script
	[ "$CODE" = 0 ] || fail_case "exit $CODE: $ERR"
	local lib="$T/home/.local/lib/slack-cli" skill="$T/home/.claude/skills/slack-cli"
	assert_file "$lib/assets/LICENSE"
	[ "$(cat "$lib/assets/VERSION")" = v1.2.3 ] || fail_case "release version not kept in assets"
	assert_file "$lib/assets/LEGAL/LICENSE"
	assert_no_file "$skill"
	assert_not_contains "$(calls)" 'go '
	assert_contains "$(calls)" '/download/v1.2.3/slack-cli_v1.2.3_linux_amd64.tar.gz'
	cp "$lib/slack-cli" "$T/before"
	: >"$T/calls"
	fixture v1.2.4 linux amd64
	printf '\ncorrupt' >>"$T/releases/v1.2.4/slack-cli_v1.2.4_linux_amd64.tar.gz"
	run_script
	[ "$CODE" != 0 ] || fail_case 'accepted corrupt archive'
	cmp -s "$lib/slack-cli" "$T/before" || fail_case 'replaced binary on checksum failure'
	assert_not_contains "$(calls)" 'systemctl '
	EXTRA_ENV="$EXTRA_ENV STUB_DOWNLOAD_FAIL=1" run_script
	[ "$CODE" != 0 ] || fail_case 'accepted failed download'
	cmp -s "$lib/slack-cli" "$T/before" || fail_case 'replaced binary on download failure'
	fixture v1.2.4 linux amd64
	run_script --version v1.2.3 --install-skill claude
	[ "$CODE" = 0 ] || fail_case "explicit version exit $CODE: $ERR"
	[ "$(cat "$T/state/running")" = v1.2.3 ] || fail_case 'explicit version ignored'
	[ "$(readlink "$skill")" = "$lib/assets/skills/slack-cli" ] || fail_case 'skill not stable'
	printf '\nOld installed content\n' >>"$lib/assets/skills/slack-cli/SKILL.md"
	touch "$lib/assets/skills/slack-cli/obsolete.md"
	run_script
	[ "$CODE" = 0 ] || fail_case "upgrade exit $CODE: $ERR"
	[ "$(cat "$T/state/running")" = v1.2.4 ] || fail_case 'upgrade ignored'
	cmp -s "$lib/assets/skills/slack-cli/SKILL.md" "$ROOT/skills/slack-cli/SKILL.md" || fail_case 'owned skill not upgraded'
	assert_no_file "$lib/assets/skills/slack-cli/obsolete.md"
	mkdir -p "$T/home/.local/share/slack-cli"
	SCRIPT="$lib/assets/scripts/install/install.sh"
	EXTRA_ENV="$EXTRA_ENV STUB_DOWNLOAD_FAIL=1"
	run_script --uninstall
	[ "$CODE" = 0 ] || fail_case "offline uninstall exit $CODE: $ERR"
	assert_no_file "$skill"
	assert_file "$lib/paths.json"
	assert_file "$SCRIPT"
	mkdir -p "$T/run/slack-cli"
	python3 -c 'import socket,sys; socket.socket(socket.AF_UNIX).bind(sys.argv[1])' "$T/run/slack-cli/daemon.sock"
	run_script --uninstall --purge
	[ "$CODE" != 0 ] || fail_case "purged with unverifiable socket and no binary"
	assert_file "$T/home/.local/share/slack-cli"
	rm "$T/run/slack-cli/daemon.sock"
	run_script --uninstall --purge
	[ "$CODE" = 0 ] || fail_case "offline later purge exit $CODE: $ERR"
	assert_no_file "$lib"
	assert_no_file "$T/home/.local/share/slack-cli"
	assert_not_contains "$(calls)" 'go '
	rm -rf "$T"
}

binary_skills() {
	binary_env unrelated_skill_conflict
	fixture v1.2.3 linux amd64
	local skill="$T/home/.claude/skills/slack-cli" lib="$T/home/.local/lib/slack-cli"
	mkdir -p "$skill"
	printf 'user skill\n' >"$skill/SKILL.md"
	run_script --install-skill claude
	[ "$CODE" != 0 ] || fail_case 'overwrote unrelated skill'
	assert_no_file "$lib/slack-cli"
	[ "$(cat "$skill/SKILL.md")" = 'user skill' ] || fail_case 'changed unrelated content'
	run_script
	[ "$CODE" = 0 ] || fail_case "opt-out conflict exit $CODE: $ERR"
	run_script --uninstall --purge
	assert_file "$skill/SKILL.md"
	rm -rf "$T"

	binary_env replaced_owned_skill
	fixture v1.2.3 linux amd64
	run_script --install-skill claude
	skill="$T/home/.claude/skills/slack-cli"
	rm "$skill"
	ln -s "$T/unrelated" "$skill"
	run_script --uninstall --purge
	[ "$CODE" = 0 ] || fail_case "uninstall exit $CODE: $ERR"
	[ "$(readlink "$skill")" = "$T/unrelated" ] || fail_case 'removed user replacement'
	rm -rf "$T"
}

binary_platforms() {
	local os arch release_os
	for os in Linux Darwin; do
		for arch in x86_64 arm64; do
			binary_env "platform_${os}_${arch}"
			OS=$os; release_os=linux; [ "$os" != Darwin ] || release_os=darwin
			local release_arch=amd64; [ "$arch" != arm64 ] || release_arch=arm64
			fixture v1.2.3 "$release_os" "$release_arch"
			EXTRA_ENV="$EXTRA_ENV STUB_ARCH=$arch"
			run_script
			[ "$CODE" = 0 ] || fail_case "exit $CODE: $ERR"
			assert_contains "$(calls)" "slack-cli_v1.2.3_${release_os}_${release_arch}.tar.gz"
			rm -rf "$T"
		done
	done
}

binary_upgrade
binary_skills
binary_platforms
if [ "$FAILED" = 0 ]; then printf 'binary install tests: ok\n'; else exit 1; fi
