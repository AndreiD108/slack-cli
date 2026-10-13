# Stable installed assets and explicit companion skill ownership.

preflight_assets() {
	ASSETS="$LIB_DIR/assets"
	SKILL_TARGET="$HOME/.claude/skills/slack-cli"
	SKILL_RECORD="$LIB_DIR/skill-link"
	if [ -e "$ASSETS" ] || [ -L "$ASSETS" ]; then
		[ ! -L "$ASSETS" ] && [ -f "$ASSETS/.managed" ] ||
			fail "$ASSETS already exists and is not owned by this installer; move it aside and retry"
	fi
	if [ -f "$SKILL_RECORD" ]; then
		[ "$(cat "$SKILL_RECORD")" = "$SKILL_TARGET" ] || fail "invalid skill ownership record; inspect $SKILL_RECORD"
		INSTALL_SKILL=claude
	fi
	if [ "$INSTALL_SKILL" = claude ] && { [ -e "$SKILL_TARGET" ] || [ -L "$SKILL_TARGET" ]; }; then
		[ -f "$SKILL_RECORD" ] && [ -L "$SKILL_TARGET" ] &&
			[ "$(readlink "$SKILL_TARGET")" = "$ASSETS/skills/slack-cli" ] ||
			fail "$SKILL_TARGET already exists and is not owned by this installer; move it aside, or remove $SKILL_RECORD and omit --install-skill to keep your replacement"
	fi
	STAGED_ASSETS="$WORK/assets"
	mkdir -p "$STAGED_ASSETS/scripts/install" "$STAGED_ASSETS/skills"
	cp "$ASSET_ROOT/scripts/install/"*.sh "$STAGED_ASSETS/scripts/install/"
	cp -R "$ASSET_ROOT/scripts/install/units" "$STAGED_ASSETS/scripts/install/"
	cp -R "$ASSET_ROOT/skills/slack-cli" "$STAGED_ASSETS/skills/"
	cp "$ASSET_ROOT/LICENSE" "$ASSET_ROOT/THIRD_PARTY_NOTICES.md" "$STAGED_ASSETS/"
	if [ "$SOURCE" = 1 ]; then
		bash "$REPO_ROOT/scripts/release/notices.sh" "$STAGED_ASSETS/LEGAL"
	else
		cp -R "$ASSET_ROOT/LEGAL" "$ASSET_ROOT/VERSION" "$STAGED_ASSETS/"
	fi
	printf 'slack-cli installer assets
' >"$STAGED_ASSETS/.managed"
}

install_assets() {
	mkdir -p "$LIB_DIR"
	local staged
	staged=$(mktemp -d "$LIB_DIR/.assets.XXXXXX")
	cp -R "$STAGED_ASSETS" "$staged/new"
	[ ! -d "$ASSETS" ] || mv "$ASSETS" "$staged/old"
	if ! mv "$staged/new" "$ASSETS"; then
		[ ! -d "$staged/old" ] || mv "$staged/old" "$ASSETS"
		fail "could not install assets; inspect $staged and retry"
	fi
	rm -rf "$staged"
	if [ "$INSTALL_SKILL" = claude ]; then
		mkdir -p "$(dirname "$SKILL_TARGET")"
		ln -sfn "$ASSETS/skills/slack-cli" "$SKILL_TARGET"
		printf '%s
' "$SKILL_TARGET" >"$SKILL_RECORD"
	fi
}

remove_assets() {
	local assets="$LIB_DIR/assets" record="$LIB_DIR/skill-link" target="$HOME/.claude/skills/slack-cli"
	if [ -f "$record" ] && [ "$(cat "$record")" = "$target" ]; then
		if [ -L "$target" ] && [ "$(readlink "$target")" = "$assets/skills/slack-cli" ]; then
			rm "$target"
		fi
		rm "$record"
	fi
	if [ "$PURGE" = 1 ] && [ ! -L "$assets" ] && [ -f "$assets/.managed" ]; then
		rm -rf "$assets"
	fi
}
