#!/usr/bin/env bash
# Guard against unnoticed protocol breaks.
#
# Usage: scripts/proto-compat.sh [AGAINST_REF]   (default: origin/main)
#
# Compares proto/ of the working tree with proto/ at AGAINST_REF using
# `buf breaking` (category WIRE_JSON, see proto/buf.yaml). If the contract
# breaks, internal/version/version.go must raise ProtocolLevel above the
# reference value AND set MinAppLevel == ProtocolLevel. No break: always ok.
# The reference is read with `git archive`, nothing is checked out.
#
# buf: $BUF, else `buf` on PATH, else the pinned binary in bin/tools
# (installed by scripts/install-buf.sh).
# Exit: 0 ok, 1 break without level bump, 2 tool/usage error.
set -euo pipefail

ref="${1:-origin/main}"
root="$(cd "$(dirname "$0")/.." && pwd)"
cd "$root"

fail() { echo "proto-compat: $*" >&2; exit 2; }

buf="${BUF:-}"
if [ -z "$buf" ]; then
  if command -v buf >/dev/null 2>&1; then buf="$(command -v buf)"; else
    buf="$(scripts/install-buf.sh)" || fail "buf not available"
  fi
fi

git rev-parse --verify --quiet "$ref^{commit}" >/dev/null \
  || fail "reference '$ref' not found (shallow clone? use fetch-depth: 0)"

if ! git cat-file -e "$ref:proto" 2>/dev/null; then
  echo "proto-compat: $ref has no proto/, nothing to compare"
  exit 0
fi

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
mkdir "$tmp/base"
git archive "$ref" proto internal/version/version.go | tar -x -C "$tmp/base" \
  || fail "cannot extract $ref"
# the rules come from the current buf.yaml; the baseline needs a module root too
cp proto/buf.yaml "$tmp/base/proto/buf.yaml"

set +e
out="$("$buf" breaking proto --against "$tmp/base/proto" 2>&1)"
rc=$?
set -e
case $rc in
  0) echo "proto-compat: no wire-breaking change against $ref"; exit 0 ;;
  100) ;;
  *) echo "$out" >&2; fail "buf failed (exit $rc)" ;;
esac

level() { # file name
  local v
  v="$(grep -E "^const $2 = [0-9]+\$" "$1" | head -n1 | sed -E 's/.*= ([0-9]+)$/\1/')" || true
  [ -n "$v" ] || fail "cannot read '$2' from $1"
  echo "$v"
}
old_pl="$(level "$tmp/base/internal/version/version.go" ProtocolLevel)"
new_pl="$(level internal/version/version.go ProtocolLevel)"
new_min="$(level internal/version/version.go MinAppLevel)"

echo "$out"
if [ "$new_pl" -gt "$old_pl" ] && [ "$new_min" -eq "$new_pl" ]; then
  echo "proto-compat: break against $ref is covered (ProtocolLevel $old_pl -> $new_pl, MinAppLevel $new_min)"
  exit 0
fi
echo "proto-compat: wire-breaking change against $ref without a level bump." >&2
echo "  need ProtocolLevel > $old_pl and MinAppLevel == ProtocolLevel; have ProtocolLevel=$new_pl MinAppLevel=$new_min" >&2
exit 1
