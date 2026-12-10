#!/bin/sh
# Release build: cross-compile the five platform binaries into the skill
# folder (skills/picrunch), stamp the version, and regenerate the
# checksum manifest (checksums.txt, sha256sum format).
#
# Usage: ./release.sh [version]
#   version defaults to `git describe` for HEAD (an exact tag vX.Y.Z on a
#   release commit). CI passes the version extracted from the committed
#   binary's doctor output, so the stamp never has to be re-derived.
#
# Refuses to run on a dirty working tree (release output under
# skills/picrunch is excluded, so rebuilding after a commit is fine) and
# refuses a Go toolchain other than the exact pin in go.mod's toolchain
# line. Builds are reproducible: CGO_ENABLED=0, -trimpath,
# -buildvcs=false, -ldflags "-s -w" — the CI release job rebuilds and
# compares hashes against the committed binaries to prove it.
set -eu

cd "$(dirname "$0")"
SKILL_DIR=skills/picrunch

if [ -n "$(git status --porcelain -- . ":(exclude)$SKILL_DIR")" ]; then
	echo "release.sh: refusing to run on a dirty working tree; commit first" >&2
	git status --short -- . ":(exclude)$SKILL_DIR" >&2
	exit 1
fi

pin=$(awk '/^toolchain / {print $2}' go.mod)
local_go=$(go version | awk '{print $3}')
if [ -z "$pin" ] || [ "$local_go" != "$pin" ]; then
	echo "release.sh: Go toolchain $local_go does not match pinned $pin (go.mod toolchain line)" >&2
	exit 1
fi
export GOTOOLCHAIN=local

version=${1:-$(git describe --tags --exact-match 2>/dev/null || git describe --tags)}
case $version in
v[0-9]*.[0-9]*.[0-9]*)
	;;
*)
	echo "release.sh: version '$version' is not a vX.Y.Z tag (tag HEAD or pass one)" >&2
	exit 1
	;;
esac

mkdir -p "$SKILL_DIR"
for target in linux/amd64 linux/arm64 windows/amd64 darwin/amd64 darwin/arm64; do
	goos=${target%/*}
	goarch=${target#*/}
	out="$SKILL_DIR/picrunch-$goos-$goarch"
	if [ "$goos" = windows ]; then
		out=$out.exe
	fi
	CGO_ENABLED=0 GOOS=$goos GOARCH=$goarch go build \
		-trimpath -buildvcs=false \
		-ldflags "-s -w -X main.version=$version" \
		-o "$out" .
done

# Deterministic manifest: one '<sha256>  <name>' line per binary, sorted.
(
	cd "$SKILL_DIR"
	files=$(ls picrunch-* | sort)
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum $files
	else
		shasum -a 256 $files
	fi
) >"$SKILL_DIR/checksums.txt"

echo "release.sh: built $version into $SKILL_DIR (see checksums.txt)"
