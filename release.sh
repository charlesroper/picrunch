#!/bin/sh
# Release build: cross-compile the five platform binaries into the skill
# folder (skills/picrunch), stamp the version, and regenerate the
# checksum manifest (checksums.txt, sha256sum format).
#
# Usage: ./release.sh [version]
#   version defaults to the exact git tag on HEAD (vX.Y.Z on the release
#   commit; off-tag HEAD refuses). CI passes the version extracted from
#   the committed binary's doctor output instead.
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

if [ -n "$(git status --porcelain --untracked-files=no -- . ":(exclude)$SKILL_DIR")" ]; then
	echo "release.sh: refusing to run on a dirty working tree; commit first" >&2
	git status --short --untracked-files=no -- . ":(exclude)$SKILL_DIR" >&2
	exit 1
fi

pin=$(awk '/^toolchain / {print $2}' go.mod)
local_go=$(go version | awk '{print $3}')
if [ -z "$pin" ] || [ "$local_go" != "$pin" ]; then
	echo "release.sh: Go toolchain $local_go does not match pinned $pin (go.mod toolchain line)" >&2
	exit 1
fi
export GOTOOLCHAIN=local

version=${1:-$(git describe --tags --exact-match 2>/dev/null || true)}
if [ -z "$version" ]; then
	echo "release.sh: HEAD has no exact git tag; tag the release commit (e.g. git tag v0.1.0) or pass a version" >&2
	exit 1
fi
if ! printf '%s\n' "$version" | grep -Eq '^v[0-9]+\.[0-9]+\.[0-9]+$'; then
	echo "release.sh: version '$version' is not a vX.Y.Z SemVer tag" >&2
	exit 1
fi

mkdir -p "$SKILL_DIR"
# The five release outputs, named explicitly so the manifest below can
# never sweep stray picrunch-* files into checksums.txt.
files="picrunch-darwin-amd64 picrunch-darwin-arm64 picrunch-linux-amd64 picrunch-linux-arm64 picrunch-windows-amd64.exe"
rm -f "$SKILL_DIR"/picrunch-*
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

# Deterministic manifest: one '<sha256>  <name>' line per binary, in
# sorted (alphabetical) order as listed in $files.
(
	cd "$SKILL_DIR"
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum $files
	else
		shasum -a 256 $files
	fi
) >"$SKILL_DIR/checksums.txt"

echo "release.sh: built $version into $SKILL_DIR (see checksums.txt)"
