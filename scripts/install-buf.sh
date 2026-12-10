#!/usr/bin/env bash
# Installs the pinned buf release into DEST (default: bin/tools) after a
# SHA-256 check and prints the path of the binary. Single source of the pin,
# used by CI and `make proto-compat`.
#
# To bump: set BUF_VERSION and take the hashes of the raw binaries
# (buf-<OS>-<arch>) from https://github.com/bufbuild/buf/releases/download/<version>/sha256.txt
# Pick a release that is at least 14 days old. When bumping, also verify
# sha256.txt.minisig (same release page) against buf's public minisign key
# before trusting the hashes.
set -euo pipefail

BUF_VERSION="v1.75.0"
SHA_Darwin_arm64="f71b009ebd8530b12fd85b060c6c245e15d6e5110ccc8da48d8b6fa71e59330b"
SHA_Darwin_x86_64="ff6d0979143c661d59178a032c57be883b2ac03dc9bf7d00ffca222b0354bd46"
SHA_Linux_aarch64="00eb190aa82df17f393e05b04889cc60a0b13b3259d336e21a87d5f23ab4fd26"
SHA_Linux_x86_64="fad1e38d6909bbb583a4da81d8c02a01046e2cd663bde7e337dd24277393764b"

if [ "${1:-}" = "--version" ]; then echo "$BUF_VERSION"; exit 0; fi

root="$(cd "$(dirname "$0")/.." && pwd)"
dest="${1:-${BUF_INSTALL_DIR:-$root/bin/tools}}"
os="$(uname -s)"
arch="$(uname -m)"
[ "$arch" = "arm64" ] && [ "$os" = "Linux" ] && arch="aarch64"
var="SHA_${os}_${arch}"
want="${!var:-}"
if [ -z "$want" ]; then
  echo "install-buf: unsupported platform $os/$arch" >&2
  exit 2
fi

bin="$dest/buf-$BUF_VERSION"
sha() { if command -v sha256sum >/dev/null; then sha256sum "$1"; else shasum -a 256 "$1"; fi | cut -d' ' -f1; }

if [ ! -x "$bin" ] || [ "$(sha "$bin")" != "$want" ]; then
  mkdir -p "$dest"
  tmp="$(mktemp "$dest/.buf.XXXXXX")"
  trap 'rm -f "$tmp"' EXIT
  curl -fsSL --retry 3 -o "$tmp" "https://github.com/bufbuild/buf/releases/download/$BUF_VERSION/buf-$os-$arch"
  if [ "$(sha "$tmp")" != "$want" ]; then
    echo "install-buf: SHA-256 mismatch for buf $BUF_VERSION ($os/$arch)" >&2
    exit 2
  fi
  chmod +x "$tmp"
  mv "$tmp" "$bin"
  trap - EXIT
fi
echo "$bin"
