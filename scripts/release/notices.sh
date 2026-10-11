#!/usr/bin/env bash
# Collect a conservative superset of vendored and Go runtime legal notices, offline.
set -euo pipefail
ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
OUT=${1:?usage: notices.sh output-directory}
mkdir -p "$OUT"
OUT=$(cd "$OUT" && pwd)
GOROOT=$(go env GOROOT)
collect() {
	local root=$1 prefix=$2 path
	while IFS= read -r path; do
		mkdir -p "$OUT/$prefix/$(dirname "$path")"
		cp "$root/$path" "$OUT/$prefix/$path"
	done < <(cd "$root" && find . -type f \
		\( -iname 'LICENSE*' -o -iname 'LICENCE*' -o -iname 'NOTICE*' -o \
		-iname 'COPYING*' -o -iname 'COPYRIGHT*' -o -iname 'PATENTS*' \) ! -name '*.go' | LC_ALL=C sort)
}
collect "$ROOT/vendor" vendor
cp "$ROOT/vendor/modules.txt" "$OUT/modules.txt"
while read -r module; do
	[ -d "$OUT/vendor/$module" ] || { printf 'Missing legal metadata for %s\n' "$module" >&2; exit 1; }
done < <(awk '$1 == "#" && $3 ~ /^v/ {print $2}' "$ROOT/vendor/modules.txt")
mkdir -p "$OUT/go"
cp "$GOROOT/LICENSE" "$GOROOT/PATENTS" "$OUT/go/"
collect "$GOROOT/src/vendor" go/src/vendor
collect "$GOROOT/src/crypto/internal/boring" go/src/crypto/internal/boring
printf 'Conservative notice bundle: all vendored modules, not only linked packages.\nNo project license is granted by these third-party notices.\n' >"$OUT/README.txt"
if command -v sha256sum >/dev/null; then HASH=(sha256sum); else HASH=(shasum -a 256); fi
(cd "$OUT"; find . -type f ! -name SHA256SUMS | LC_ALL=C sort | while IFS= read -r p; do "${HASH[@]}" "$p"; done) >"$OUT/SHA256SUMS"
