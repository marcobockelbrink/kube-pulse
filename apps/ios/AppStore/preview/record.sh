#!/usr/bin/env bash
# Records the app preview for the App Store: the demo (debug build only) driven by the UI test
# StoreCapture.testPreviewTour, one take per language. After that: render.py.
#
# Run from the repo root: bash apps/ios/AppStore/preview/record.sh
# Environment: SIM_UDID (required: an iPhone with 1320×2868, e.g. iPhone 17 Pro Max), LANGS (default "de en"),
#           OUT (default ~/Documents/kube-pulse/app-preview/raw), SKIP_BUILD=1 (use the existing build),
#           DERIVED (default ~/kube-pulse-dev/DerivedData-shots, outside the repo).
set -euo pipefail

IOS="$(cd "$(dirname "$0")/../.." && pwd)"
: "${SIM_UDID:?set SIM_UDID, see xcrun simctl list devices}"
OUT="${OUT:-$HOME/Documents/kube-pulse/app-preview/raw}"
DERIVED="${DERIVED:-$HOME/kube-pulse-dev/DerivedData-shots}"
SIGNING=(CODE_SIGN_IDENTITY=- CODE_SIGN_STYLE=Manual DEVELOPMENT_TEAM= PROVISIONING_PROFILE_SPECIFIER=)
XCODEBUILD=(xcodebuild -project "$IOS/KubePulse.xcodeproj" -scheme KubePulse -destination "id=$SIM_UDID"
  -derivedDataPath "$DERIVED" -onlyUsePackageVersionsFromResolvedFile "${SIGNING[@]}")
mkdir -p "$OUT"

if [ "${SKIP_BUILD:-0}" != 1 ]; then
  make -C "$IOS" project >/dev/null
  "${XCODEBUILD[@]}" build-for-testing -quiet
fi

xcrun simctl boot "$SIM_UDID" 2>/dev/null || true
xcrun simctl bootstatus "$SIM_UDID" -b >/dev/null
xcrun simctl ui "$SIM_UDID" appearance light
xcrun simctl status_bar "$SIM_UDID" override --time 9:41 --batteryState charged --batteryLevel 100 \
  --dataNetwork wifi --wifiMode active --wifiBars 3 --cellularMode active --cellularBars 4

recorder=""
trap '[ -z "$recorder" ] || kill -INT "$recorder" 2>/dev/null || true' EXIT

for lang in ${LANGS:-de en}; do
  log="$OUT/$lang.log"
  rm -f "$OUT/$lang.rec"; : > "$OUT/$lang.rec"
  xcrun simctl io "$SIM_UDID" recordVideo --codec=h264 --force "$OUT/$lang.mov" 2>> "$OUT/$lang.rec" &
  recorder=$!
  # The clock of the marks starts with the first recorded frame.
  until grep -q "Recording started" "$OUT/$lang.rec"; do
    kill -0 "$recorder" 2>/dev/null || { echo "ERROR: recording did not start" >&2; cat "$OUT/$lang.rec" >&2; exit 1; }
    sleep 0.05
  done
  start="$(python3 -I -c 'import time; print(f"{time.time():.3f}")')"
  ok=0
  TEST_RUNNER_KP_CAPTURE=preview TEST_RUNNER_KP_LANG="$lang" "${XCODEBUILD[@]}" test-without-building \
    -only-testing:KubePulseUITests/StoreCapture/testPreviewTour > "$log" 2>&1 || ok=$?
  kill -INT "$recorder" 2>/dev/null || { echo "ERROR: recording stopped early, see $OUT/$lang.rec" >&2; exit 1; }
  wait "$recorder" || true
  recorder=""
  [ "$ok" = 0 ] || { echo "ERROR: tour failed, see $log" >&2; exit 1; }
  { echo "start $start"; sed -n 's/^KPMARK //p' "$log"; } > "$OUT/$lang.marks"
  grep -q '^end ' "$OUT/$lang.marks" || { echo "ERROR: no marks in $log (test skipped?)" >&2; exit 1; }
  echo "$OUT/$lang.mov"
done
