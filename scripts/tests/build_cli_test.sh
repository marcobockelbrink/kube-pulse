#!/usr/bin/env bash
# Tests scripts/build-cli.sh: one archive per release platform, a checksum
# file that verifies, a runnable binary for this machine, refused bad tags.
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
root="$(cd "$here/../.." && pwd)"
script="$root/scripts/build-cli.sh"
tmp="$(mktemp -d "${TMPDIR:-/tmp}/kp-build-cli.XXXXXX")"
trap 'rm -rf "$tmp"' EXIT
fails=0
ok() { echo "ok   $1"; }
bad() { echo "FAIL $1: $2"; fails=$((fails + 1)); }

sha256() { if command -v sha256sum >/dev/null; then sha256sum "$@"; else shasum -a 256 "$@"; fi; }

# a: a valid tag builds all platforms
if bash "$script" v9.8.7 "$root" "$tmp/out" >"$tmp/a.log" 2>&1; then
  want=(kubepulse_9.8.7_SHA256SUMS
    kubepulse_9.8.7_darwin_amd64.tar.gz kubepulse_9.8.7_darwin_arm64.tar.gz
    kubepulse_9.8.7_linux_amd64.tar.gz kubepulse_9.8.7_linux_arm64.tar.gz
    kubepulse_9.8.7_windows_amd64.zip kubepulse_9.8.7_windows_arm64.zip)
  have="$(find "$tmp/out" -mindepth 1 -maxdepth 1 -exec basename {} \; | LC_ALL=C sort | tr '\n' ' ')"
  if [ "$have" = "$(printf '%s\n' "${want[@]}" | LC_ALL=C sort | tr '\n' ' ')" ]; then ok "a all platforms and checksum file"
  else bad "a all platforms and checksum file" "got: $have"; fi
else
  bad "a all platforms and checksum file" "script failed: $(tail -3 "$tmp/a.log")"
fi

# b: the checksum file covers every archive and verifies
if [ -f "$tmp/out/kubepulse_9.8.7_SHA256SUMS" ]; then
  n="$(wc -l <"$tmp/out/kubepulse_9.8.7_SHA256SUMS" | tr -d ' ')"
  if [ "$n" = 6 ] && (cd "$tmp/out" && sha256 -c kubepulse_9.8.7_SHA256SUMS >/dev/null 2>&1); then ok "b checksums verify"
  else bad "b checksums verify" "lines=$n or mismatch"; fi
else
  bad "b checksums verify" "no checksum file"
fi

# c: the archive for this machine holds a runnable kubepulse that reports the
#    release version (kubepulse --version), plus LICENSE and README
os="$(uname -s | tr '[:upper:]' '[:lower:]')"
arch="$(uname -m)"; case "$arch" in x86_64) arch=amd64 ;; aarch64) arch=arm64 ;; esac
arc="$tmp/out/kubepulse_9.8.7_${os}_${arch}.tar.gz"
if [ -f "$arc" ]; then
  mkdir -p "$tmp/x" && tar -xzf "$arc" -C "$tmp/x"
  d="$tmp/x/kubepulse_9.8.7_${os}_${arch}"
  if [ -x "$d/kubepulse" ] && [ -f "$d/LICENSE" ] && [ -f "$d/README.md" ] \
     && grep -q "setup-link" <<<"$("$d/kubepulse" --help 2>&1 || true)" \
     && [ "$("$d/kubepulse" --version 2>&1)" = "kubepulse 9.8.7" ]; then ok "c runnable binary with LICENSE and README"
  else bad "c runnable binary with LICENSE and README" "contents: $(find "$d" -mindepth 1 -maxdepth 1 -exec basename {} \; 2>/dev/null | tr '\n' ' ')"; fi
else
  bad "c runnable binary with LICENSE and README" "no archive for ${os}_${arch}"
fi

# d: tags that are not vX.Y.Z are refused before anything is built
for t in 0.8.0 v0.8 'v1.2.3;id' ''; do
  if bash "$script" "$t" "$root" "$tmp/d" >/dev/null 2>&1; then bad "d refuses tag '$t'" "exit 0"
  elif [ -e "$tmp/d" ]; then bad "d refuses tag '$t'" "output dir created"
  else ok "d refuses tag '$t'"; fi
done

[ "$fails" = 0 ] || { echo "$fails failed"; exit 1; }
