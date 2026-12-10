#!/usr/bin/env bash
# shellcheck disable=SC2034 # the SHA_* pins are read indirectly via ${!var}
# Installs the pinned gitleaks release into DEST (default: bin/tools) after a
# SHA-256 check of the release archive and prints the path of the binary.
# Single source of the pin, used by CI, the pre-commit hook and `make secret-scan`.
#
# To bump: set GITLEAKS_VERSION and take the archive hashes from
# https://github.com/gitleaks/gitleaks/releases/download/v<version>/gitleaks_<version>_checksums.txt
# Pick a release that is at least 14 days old.
set -euo pipefail

GITLEAKS_VERSION="8.30.1"

SHA_darwin_arm64="b40ab0ae55c505963e365f271a8d3846efbc170aa17f2607f13df610a9aeb6a5"
SHA_darwin_x64="dfe101a4db2255fc85120ac7f3d25e4342c3c20cf749f2c20a18081af1952709"
SHA_linux_arm64="e4a487ee7ccd7d3a7f7ec08657610aa3606637dab924210b3aee62570fb4b080"
SHA_linux_x64="551f6fc83ea457d62a0d98237cbad105af8d557003051f41f3e7ca7b3f2470eb"

if [ "${1:-}" = "--version" ]; then echo "$GITLEAKS_VERSION"; exit 0; fi

root="$(cd "$(dirname "$0")/.." && pwd)"
dest="${1:-${GITLEAKS_INSTALL_DIR:-$root/bin/tools}}"
os="$(uname -s | tr '[:upper:]' '[:lower:]')"
arch="$(uname -m)"
case "$arch" in
  x86_64|amd64) arch="x64" ;;
  arm64|aarch64) arch="arm64" ;;
esac
var="SHA_${os}_${arch}"
want="${!var:-}"
if [ -z "$want" ]; then
  echo "install-gitleaks: unsupported platform $os/$arch" >&2
  exit 2
fi

bin="$dest/gitleaks-$GITLEAKS_VERSION"
if [ -x "$bin" ]; then echo "$bin"; exit 0; fi

sha() { if command -v sha256sum >/dev/null; then sha256sum "$1"; else shasum -a 256 "$1"; fi | cut -d' ' -f1; }
mkdir -p "$dest"
tmp="$(mktemp -d "$dest/.gitleaks.XXXXXX")"
trap 'rm -rf "$tmp"' EXIT
archive="gitleaks_${GITLEAKS_VERSION}_${os}_${arch}.tar.gz"
curl -fsSL --retry 3 -o "$tmp/$archive" \
  "https://github.com/gitleaks/gitleaks/releases/download/v$GITLEAKS_VERSION/$archive"
got="$(sha "$tmp/$archive")"
if [ "$got" != "$want" ]; then
  echo "install-gitleaks: checksum mismatch for $archive" >&2
  exit 2
fi
tar -xzf "$tmp/$archive" -C "$tmp" gitleaks
mv "$tmp/gitleaks" "$bin"
chmod +x "$bin"
echo "$bin"
