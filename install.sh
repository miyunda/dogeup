#!/bin/sh
# Install the latest dogeup release.
#   curl -fsSL https://raw.githubusercontent.com/miyunda/dogeup/main/install.sh | sh
# Environment:
#   DOGEUP_VERSION      tag to install, e.g. v0.1.0 (default: latest)
#   DOGEUP_INSTALL_DIR  target directory (default: /usr/local/bin, uses sudo if needed)
set -eu

repo="miyunda/dogeup"
version="${DOGEUP_VERSION:-latest}"
dir="${DOGEUP_INSTALL_DIR:-/usr/local/bin}"

die() { echo "dogeup install: $*" >&2; exit 1; }

os=$(uname -s | tr '[:upper:]' '[:lower:]')
case "$os" in
darwin | linux) ;;
*) die "unsupported OS: $os (build from source: go install github.com/$repo@latest)" ;;
esac
case "$(uname -m)" in
x86_64 | amd64) arch=amd64 ;;
arm64 | aarch64) arch=arm64 ;;
*) die "unsupported architecture: $(uname -m)" ;;
esac

case "$version" in
latest) base="https://github.com/$repo/releases/latest/download" ;;
v*) base="https://github.com/$repo/releases/download/$version" ;;
*) version="v$version" && base="https://github.com/$repo/releases/download/$version" ;;
esac
asset="dogeup_${os}_${arch}.tar.gz"

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

echo "Downloading $asset ($version)..."
curl -fsSL -o "$tmp/$asset" "$base/$asset" || die "download failed: $base/$asset"
curl -fsSL -o "$tmp/checksums.txt" "$base/checksums.txt" || die "download failed: $base/checksums.txt"

grep " $asset\$" "$tmp/checksums.txt" >"$tmp/want.txt" || die "no checksum for $asset in checksums.txt"
if command -v sha256sum >/dev/null 2>&1; then
	sum="sha256sum"
else
	sum="shasum -a 256"
fi
(cd "$tmp" && $sum -c want.txt >/dev/null 2>&1) || die "checksum mismatch for $asset"

tar -xzf "$tmp/$asset" -C "$tmp" dogeup
# Make sure the new binary runs before it replaces a working one.
new_version=$("$tmp/dogeup" version) || die "downloaded binary does not run on this system; nothing installed"

sudo=""
if ! mkdir -p "$dir" 2>/dev/null || [ ! -w "$dir" ]; then
	echo "Writing to $dir requires sudo."
	sudo="sudo"
	$sudo mkdir -p "$dir"
fi
$sudo install -m 755 "$tmp/dogeup" "$dir/dogeup"

echo "Installed $new_version to $dir/dogeup"
case ":$PATH:" in
*":$dir:"*) ;;
*) echo "Note: $dir is not in your PATH. Add it, e.g.: echo 'export PATH=\"$dir:\$PATH\"' >> ~/.zshrc" ;;
esac
