#!/usr/bin/env bash
# Both apps must test the same UI flows (testdata/uiflows/flows.txt); fails for a missing or an unlisted one.
# Usage: check-ui-flows.sh [repo root]
set -euo pipefail

root="${1:-$(cd "$(dirname "$0")/.." && pwd)}"
list="$root/testdata/uiflows/flows.txt"
ios="$root/apps/ios/KubePulseUITests/SmokeTests.swift"
android="$root/apps/android/app/src/androidTest/kotlin/io/github/marcobockelbrink/kubepulse/ui/DemoFlowTest.kt"

want="$(grep -vE '^[[:space:]]*(#|$)' "$list" | sort || true)"
[ -n "$want" ] || { echo "ERROR: no flows in $list" >&2; exit 1; }

# testTourThroughScreens → tourThroughScreens
ios_flows="$(sed -nE 's/^[[:space:]]*func test([A-Z][A-Za-z0-9]*)\(\).*/\1/p' "$ios" |
  awk '{ print tolower(substr($0, 1, 1)) substr($0, 2) }' | sort)"
# The function after each @Test
android_flows="$(awk '/^[[:space:]]*@Test/ { t = 1; next }
  t && /^[[:space:]]*fun / { sub(/^[[:space:]]*fun /, ""); sub(/\(.*/, ""); print; t = 0 }' "$android" | sort)"

status=0
# A switched-off test covers nothing.
if off="$(grep -nE '@Ignore|XCTSkip' "$ios" "$android")"; then
  echo "ERROR: switched-off UI flows:" >&2
  echo "$off" >&2
  status=1
fi
compare() { # <app> <flows>
  local out
  if ! out="$(diff <(echo "$want") <(echo "$2"))"; then
    echo "ERROR: $1 does not test the flows in testdata/uiflows/flows.txt (< missing, > not listed):" >&2
    grep '^[<>]' <<<"$out" >&2
    status=1
  fi
}
compare iOS "$ios_flows"
compare Android "$android_flows"
[ "$status" -ne 0 ] || echo "UI flows: iOS and Android test the same $(wc -l <<<"$want" | tr -d ' ') flows."
exit "$status"
