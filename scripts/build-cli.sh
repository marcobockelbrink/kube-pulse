#!/usr/bin/env bash
# Builds the kubepulse CLI for every release platform and packs one archive
# per platform (tar.gz, zip for Windows) plus a SHA256SUMS file.
#
#   scripts/build-cli.sh <tag vX.Y.Z> <source dir> <output dir>
#
# The source dir is a checkout of the tag (the release workflow checks the
# tag out separately, so older tags can be built with this script too).
# Static binaries (CGO_ENABLED=0), -trimpath, no local paths in the binary.
# Tested by scripts/tests/build_cli_test.sh.
set -euo pipefail

tag="${1-}" src="${2-}" out="${3-}"
if [[ ! "$tag" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
  echo "build-cli: tag must look like v1.2.3, got '$tag'" >&2; exit 2
fi
[ -n "$src" ] && [ -d "$src/cmd/kubepulse" ] || { echo "build-cli: no cmd/kubepulse in '$src'" >&2; exit 2; }
[ -n "$out" ] || { echo "build-cli: output dir missing" >&2; exit 2; }
ver="${tag#v}"

PLATFORMS=(darwin/arm64 darwin/amd64 linux/amd64 linux/arm64 windows/amd64 windows/arm64)

mkdir -p "$out"
out="$(cd "$out" && pwd)"
src="$(cd "$src" && pwd)"
work="$(mktemp -d "${TMPDIR:-/tmp}/kp-cli.XXXXXX")"
trap 'rm -rf "$work"' EXIT

archives=()
for p in "${PLATFORMS[@]}"; do
  os="${p%/*}" arch="${p#*/}"
  name="kubepulse_${ver}_${os}_${arch}"
  exe=kubepulse; [ "$os" = windows ] && exe=kubepulse.exe
  mkdir -p "$work/$name"
  (cd "$src" && CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" \
    go build -trimpath \
      -ldflags="-s -w -X github.com/kubemobadmin/kube-pulse/internal/version.Version=$ver" -o "$work/$name/$exe" ./cmd/kubepulse)
  cp "$src/LICENSE" "$src/README.md" "$work/$name/"
  if [ "$os" = windows ]; then
    (cd "$work" && rm -f "$out/$name.zip" && zip -qrX "$out/$name.zip" "$name")
    archives+=("$name.zip")
  else
    tar -czf "$out/$name.tar.gz" -C "$work" "$name"
    archives+=("$name.tar.gz")
  fi
  echo "built $name"
done

sums="kubepulse_${ver}_SHA256SUMS"
if command -v sha256sum >/dev/null; then
  (cd "$out" && sha256sum "${archives[@]}" >"$sums")
else
  (cd "$out" && shasum -a 256 "${archives[@]}" >"$sums")
fi
echo "wrote $sums"
