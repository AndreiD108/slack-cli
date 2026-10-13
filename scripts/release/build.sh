#!/usr/bin/env bash
# Build release candidates only; never creates tags or publishes assets.
set -euo pipefail
ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
VERSION=${1:?usage: build.sh vX.Y.Z new-output-directory}
OUT=${2:?usage: build.sh vX.Y.Z new-output-directory}
[[ "$VERSION" =~ ^v[0-9]+\.[0-9]+\.[0-9]+([.-][A-Za-z0-9.-]+)?$ ]] || { printf 'Invalid release version\n' >&2; exit 1; }
[ ! -e "$OUT" ] || { printf 'Output already exists: %s; choose a new directory\n' "$OUT" >&2; exit 1; }
mkdir -p "$OUT"
OUT=$(cd "$OUT" && pwd)
WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT
mkdir -p "$WORK/package/scripts/install" "$WORK/package/skills"
cp "$ROOT/scripts/install/"*.sh "$WORK/package/scripts/install/"
cp -R "$ROOT/scripts/install/units" "$WORK/package/scripts/install/"
cp -R "$ROOT/skills/slack-cli" "$WORK/package/skills/"
cp "$ROOT/LICENSE" "$ROOT/THIRD_PARTY_NOTICES.md" "$WORK/package/"
bash "$ROOT/scripts/release/notices.sh" "$WORK/package/LEGAL"
printf '%s\n' "$VERSION" >"$WORK/package/VERSION"
cp "$WORK/package/VERSION" "$OUT/VERSION"
cp "$ROOT/scripts/install/install.sh" "$OUT/install.sh"
for os in linux darwin; do
	for arch in amd64 arm64; do
		printf 'Building %s/%s %s\n' "$os" "$arch" "$VERSION"
		(cd "$ROOT"; CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -mod=vendor -trimpath \
			-ldflags "-X main.version=$VERSION" -o "$WORK/package/slack-cli" ./cmd/slack-cli)
		tar -czf "$OUT/slack-cli_${VERSION}_${os}_${arch}.tar.gz" -C "$WORK/package" .
	done
done
if command -v sha256sum >/dev/null; then HASH=(sha256sum); else HASH=(shasum -a 256); fi
(cd "$OUT"; "${HASH[@]}" VERSION install.sh *.tar.gz) >"$OUT/SHA256SUMS"
