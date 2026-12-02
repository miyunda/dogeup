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

if [ "$version" = latest ]; then
	base="https://github.com/$repo/releases/latest/download"
else
	base="https://github.com/$repo/releases/download/$version"
fi
asset="dogeup_${os}_${arch}.tar.gz"

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

echo "Downloading $asset ($version)..."
curl -fsSL -o "$tmp/$asset" "$base/$asset" || die "download failed: $base/$asset"
curl -fsSL -o "$tmp/checksums.txt" "$base/checksums.txt" || die "download failed: $base/checksums.txt"

(
	cd "$tmp"
	grep " $asset\$" checksums.txt >want.txt || die "no checksum for $asset"
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum -c want.txt >/dev/null
	else
		shasum -a 256 -c want.txt >/dev/null
	fi
) || die "checksum mismatch for $asset"

tar -xzf "$tmp/$asset" -C "$tmp" dogeup

sudo=""
if ! mkdir -p "$dir" 2>/dev/null || [ ! -w "$dir" ]; then
	echo "Writing to $dir requires sudo."
	sudo="sudo"
	$sudo mkdir -p "$dir"
fi
$sudo install -m 755 "$tmp/dogeup" "$dir/dogeup"

echo "Installed $("$dir/dogeup" version) to $dir/dogeup"
case ":$PATH:" in
*":$dir:"*) ;;
*) echo "Note: $dir is not in your PATH. Add it, e.g.: echo 'export PATH=\"$dir:\$PATH\"' >> ~/.zshrc" ;;
esac
