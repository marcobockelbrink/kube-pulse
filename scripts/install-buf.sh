#!/usr/bin/env bash
# Installs the pinned buf release into DEST (default: bin/tools) after a
# SHA-256 check and prints the path of the binary. Single source of the pin,
# used by CI and `make proto-compat`.
#
# To bump: set BUF_VERSION and take the hashes of the raw binaries
# (buf-<OS>-<arch>) from https://github.com/bufbuild/buf/releases/download/<version>/sha256.txt
set -euo pipefail

BUF_VERSION="v1.76.0"
SHA_Darwin_arm64="e911a56bc976944429e4435e754a7bcd2431354e797be622eeed891611f2664c"
SHA_Darwin_x86_64="53ebb24b13a1d9073c1b0880d4becf506409188d5a7292c1b093c5fc51e2c4a6"
SHA_Linux_aarch64="fdb1d5ab6aedbc5b87974e6266ac45c34335fc68675682809871185d0df8ed49"
SHA_Linux_x86_64="a5207dc47826c273d84ce310b803e802c44d5de7d00e999ab3f240905696a0b8"

root="$(cd "$(dirname "$0")/.." && pwd)"
dest="${1:-$root/bin/tools}"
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
