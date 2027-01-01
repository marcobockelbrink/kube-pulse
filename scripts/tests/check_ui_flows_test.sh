#!/usr/bin/env bash
# Tests for scripts/check-ui-flows.sh (both apps test the same UI flows).
set -uo pipefail

root="$(cd "$(dirname "$0")/../.." && pwd)"
check="$root/scripts/check-ui-flows.sh"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
fails=0

ios="$tmp/apps/ios/KubePulseUITests/SmokeTests.swift"
android="$tmp/apps/android/app/src/androidTest/kotlin/io/github/marcobockelbrink/kubepulse/ui/DemoFlowTest.kt"
mkdir -p "$tmp/testdata/uiflows" "$(dirname "$ios")" "$(dirname "$android")"

# <name> <expected exit code> <text expected in the output>; writes fresh files before, changes come from $4
expect() {
  printf '# comment\n\nopenPage\nrotate\n' > "$tmp/testdata/uiflows/flows.txt"
  printf '  func testOpenPage() {\n  }\n  func testRotate() throws {\n  func helper() {\n' > "$ios"
  printf '    @Test\n    fun openPage() {\n    @Test\n    @Config(x = 1)\n    fun rotate() = run {\n    private fun helper() {\n' > "$android"
  eval "$4"
  out="$("$check" "$tmp" 2>&1)"; rc=$?
  if [ "$rc" -eq "$2" ] && grep -qF -- "$3" <<<"$out"; then echo "ok   - $1"; else echo "FAIL - $1 (rc=$rc): $out"; fails=$((fails + 1)); fi
}

expect "same flows" 0 "same 2 flows" ":"
expect "missing on Android" 1 "ERROR: Android" "sed -i.bak '/fun rotate/d' '$android'"
expect "missing on iOS" 1 "ERROR: iOS" "sed -i.bak '/testRotate/d' '$ios'"
expect "not listed" 1 "> extra" "printf '    @Test\n    fun extra() {\n' >> '$android'"
expect "without @Test it does not run" 1 "< openPage" "sed -i.bak '1d' '$android'"
expect "switched off on Android" 1 "switched-off" "echo '@Ignore' >> '$android'"
expect "switched off on iOS" 1 "switched-off" "echo 'throw XCTSkip()' >> '$ios'"
expect "empty list" 1 "no flows" "echo '# nothing' > '$tmp/testdata/uiflows/flows.txt'"
if "$check" >/dev/null; then echo "ok   - this repository"; else echo "FAIL - this repository"; fails=$((fails + 1)); fi

[ "$fails" -eq 0 ] || { echo "$fails failed"; exit 1; }
