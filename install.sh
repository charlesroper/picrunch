#!/bin/sh
set -eu

download_base="${PICRUNCH_DOWNLOAD_BASE:-https://github.com/charlesroper/picrunch/releases}"
download_base="${download_base%/}"
install_dir="${PICRUNCH_INSTALL_DIR:-$HOME/.local/bin}"
if [ "$install_dir" != "/" ]; then
	install_dir="${install_dir%/}"
fi
version="${PICRUNCH_VERSION:-latest}"

fail() {
	printf 'picrunch install: %s\n' "$1" >&2
	exit 1
}

download() {
	url="$1"
	dest="$2"
	if command -v curl >/dev/null 2>&1; then
		curl -fsSL "$url" -o "$dest"
	elif command -v wget >/dev/null 2>&1; then
		wget -qO "$dest" "$url"
	else
		fail "curl or wget is required"
	fi
}

sha256_file() {
	file="$1"
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum "$file" | awk '{print $1}' | tr 'A-F' 'a-f'
	elif command -v shasum >/dev/null 2>&1; then
		shasum -a 256 "$file" | awk '{print $1}' | tr 'A-F' 'a-f'
	elif command -v openssl >/dev/null 2>&1; then
		openssl dgst -sha256 "$file" | awk '{print $NF}' | tr 'A-F' 'a-f'
	else
		fail "sha256sum, shasum, or openssl is required"
	fi
}

case "$(uname -s)" in
	Linux) os="linux" ;;
	Darwin) os="darwin" ;;
	*) fail "unsupported OS: $(uname -s)" ;;
esac

case "$(uname -m)" in
	x86_64 | amd64) arch="amd64" ;;
	aarch64 | arm64) arch="arm64" ;;
	*) fail "unsupported architecture: $(uname -m)" ;;
esac

if [ "$version" = "latest" ]; then
	url_prefix="$download_base/latest/download"
	asset=""
else
	ver="${version#v}"
	tag="v$ver"
	url_prefix="$download_base/download/$tag"
	asset="picrunch_${ver}_${os}_${arch}.tar.gz"
fi

tmpdir="$(mktemp -d)"
trap 'rm -rf "$tmpdir"' EXIT INT TERM

checksums_file="$tmpdir/checksums.txt"
download "$url_prefix/checksums.txt" "$checksums_file" || fail "failed to download $url_prefix/checksums.txt"

if [ -n "$asset" ]; then
	entry="$(awk -v target="$asset" '{
		name = $2
		sub(/^\*/, "", name)
		if (name == target) { print $1, name; exit }
	}' "$checksums_file")"
else
	pattern="^picrunch_[^/]+_${os}_${arch}\\.tar\\.gz$"
	entry="$(awk -v pat="$pattern" '{
		name = $2
		sub(/^\*/, "", name)
		if (name ~ pat) { print $1, name; exit }
	}' "$checksums_file")"
fi

if [ -z "$entry" ]; then
	fail "no checksum entry found for ${os}/${arch} in checksums.txt"
fi

expected_hash="$(printf '%s\n' "$entry" | awk '{print $1}' | tr 'A-F' 'a-f')"
asset="$(printf '%s\n' "$entry" | awk '{print $2}')"

if [ -z "$expected_hash" ] || [ -z "$asset" ]; then
	fail "malformed checksum entry for ${os}/${arch}"
fi

archive_file="$tmpdir/$asset"
download "$url_prefix/$asset" "$archive_file" || fail "failed to download $url_prefix/$asset"

actual_hash="$(sha256_file "$archive_file")"
if [ "$actual_hash" != "$expected_hash" ]; then
	fail "SHA-256 mismatch for $asset (expected $expected_hash, got $actual_hash)"
fi

extract_dir="$tmpdir/extract"
mkdir -p "$extract_dir"
tar -xzf "$archive_file" -C "$extract_dir" picrunch || fail "failed to extract picrunch from $asset"

mkdir -p "$install_dir"
cp "$extract_dir/picrunch" "$install_dir/.picrunch.tmp.$$"
chmod 755 "$install_dir/.picrunch.tmp.$$"
mv "$install_dir/.picrunch.tmp.$$" "$install_dir/picrunch"

printf 'Installed picrunch to %s/picrunch\n' "$install_dir"

case ":${PATH:-}:" in
	*":$install_dir:"*) ;;
	*) printf 'Add %s to your PATH: export PATH="%s:$PATH"\n' "$install_dir" "$install_dir" ;;
esac
