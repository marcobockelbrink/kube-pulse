#!/usr/bin/env bash
# shellcheck disable=SC2015,SC2016 # "a && pass || fail" and literal $ in single quotes are intended
# Tests for scripts/retry.sh (retries of cosign sign/attest in image.yml).
# Pauses set to 0 s, so that the test stays fast.
set -uo pipefail

root="$(cd "$(dirname "$0")/../.." && pwd)"
retry="$root/scripts/retry.sh"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
export RETRY_DELAY=0
fails=0
pass() { echo "ok   - $1"; }
fail() { echo "FAIL - $1"; fails=$((fails + 1)); }

# Counts its calls in $1 and succeeds from call number $2 on.
flaky() { printf 'n=$(cat %q 2>/dev/null || echo 0); n=$((n+1)); echo $n > %q; [ $n -ge %d ]' "$1" "$1" "$2"; }

# 1. Succeeds at once: one call, exit 0.
c="$tmp/c1"
"$retry" bash -c "$(flaky "$c" 1)" 2>/dev/null && rc=0 || rc=$?
[ "$rc" -eq 0 ] && [ "$(cat "$c")" = 1 ] && pass "success on first try" || fail "success on first try (rc=$rc calls=$(cat "$c"))"

# 2. Two failures (e.g. Rekor 500), then success: exit 0 after 3 calls.
c="$tmp/c2"
"$retry" bash -c "$(flaky "$c" 3)" 2>/dev/null && rc=0 || rc=$?
[ "$rc" -eq 0 ] && [ "$(cat "$c")" = 3 ] && pass "retries until success" || fail "retries until success (rc=$rc calls=$(cat "$c"))"

# 3. Always fails: gives up after RETRY_ATTEMPTS and passes on the exit code.
c="$tmp/c3"
RETRY_ATTEMPTS=3 "$retry" bash -c "echo x >> $(printf %q "$c"); exit 7" 2>/dev/null && rc=0 || rc=$?
[ "$rc" -eq 7 ] && [ "$(wc -l < "$c" | tr -d ' ')" = 3 ] && pass "gives up after RETRY_ATTEMPTS, keeps exit code" || fail "gives up after RETRY_ATTEMPTS (rc=$rc)"

# 4. Arguments with spaces arrive unchanged.
out="$("$retry" printf '%s|' "a b" "" 'c$d' 2>/dev/null)"
[ "$out" = 'a b||c$d|' ] && pass "passes arguments unchanged" || fail "passes arguments unchanged (got '$out')"

# 5. Without a command: exit 2 with a hint.
"$retry" >/dev/null 2>&1 && rc=0 || rc=$?
[ "$rc" -eq 2 ] && pass "no command -> exit 2" || fail "no command -> exit 2 (rc=$rc)"

# 6. Command missing (127): no waiting, give up at once.
err="$("$retry" kp-no-such-command-xyz 2>&1 >/dev/null)" && rc=0 || rc=$?
[ "$rc" -eq 127 ] && ! grep -q "next try" <<<"$err" && pass "missing command fails at once" || fail "missing command fails at once (rc=$rc)"

# 7. Nonsensical setting: exit 2 with a clear message, the command does not run.
c="$tmp/c7"
err="$(RETRY_ATTEMPTS=abc "$retry" bash -c "echo x > $(printf %q "$c")" 2>&1)" && rc=0 || rc=$?
[ "$rc" -eq 2 ] && [ ! -e "$c" ] && grep -q "RETRY_ATTEMPTS" <<<"$err" && pass "rejects non-numeric RETRY_ATTEMPTS" || fail "rejects non-numeric RETRY_ATTEMPTS (rc=$rc)"

if [ "$fails" -gt 0 ]; then
  echo "$fails test(s) failed"
  exit 1
fi
echo "all retry tests passed"
