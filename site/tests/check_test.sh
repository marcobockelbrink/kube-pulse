#!/usr/bin/env bash
# Tests for site/check.sh: runs the checker over each fixture.
set -uo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
check="$here/../check.sh"
fail=0

run() { # name expected_exit expected_text
  local out rc
  out="$(bash "$check" "$here/fixtures/$1" 2>&1)"; rc=$?
  if [ "$rc" -ne "$2" ]; then
    echo "FAIL $1: exit $rc, expected $2"; echo "$out"; fail=1; return
  fi
  if [ -n "$3" ] && ! grep -q "$3" <<<"$out"; then
    echo "FAIL $1: output lacks '$3'"; echo "$out"; fail=1; return
  fi
  echo "ok   $1"
}

run ok 0 ""
run bad-link 1 "broken link"
run inline-style 1 "inline style"
run external-src 1 "external resource"
run missing-pair 1 "missing language pair"
run abs-alternate 0 ""
run abs-stylesheet 1 "external resource: https://cdn.example.org/x.css"
run preconnect 1 "external resource: https://x.example"
run dns-prefetch 1 "external resource"
run other-script 1 "script element"
run json-ld 0 ""
run json-ld-src 1 "script element"
run no-stats 1 "en/index.html: missing statistics script"
run store-no-event 1 "store link without data-umami-event"
run stats-twice 1 "statistics script more than once"
run external-poster 1 "external resource: https://evil.example/p.jpg"
exit "$fail"
