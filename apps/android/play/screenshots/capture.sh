#!/usr/bin/env bash
# Phone screenshots for Google Play (1080 × 1920, light, demo data, debug build) per language into
# play/screenshots/{de-DE,en-US}/. Needs a running emulator (adb) and the debug APK.
#
# Run from the repo root: bash apps/android/play/screenshots/capture.sh
# Environment: ADB (default: adb from the Android SDK), APK (default: debug APK of the build),
#           SKIP_INSTALL=1 (use the installed app), WAIT (seconds per scene, default 12).
set -euo pipefail

HERE="$(cd "$(dirname "$0")" && pwd)"
ANDROID="$(cd "$HERE/../.." && pwd)"
ADB="${ADB:-$HOME/Library/Android/sdk/platform-tools/adb}"
APK="${APK:-$ANDROID/app/build/outputs/apk/debug/app-debug.apk}"
PKG=io.github.marcobockelbrink.kubepulse
WAIT="${WAIT:-12}"

# Only against an emulator: the script changes screen size, rotation and night mode.
[ "$("$ADB" get-state 2>/dev/null)" = device ] || { echo "ERROR: no emulator via adb" >&2; exit 1; }
"$ADB" shell getprop ro.kernel.qemu | grep -q 1 || [ -n "${ANDROID_SERIAL:-}" ] \
  || { echo "ERROR: not an emulator (for a real device set ANDROID_SERIAL)" >&2; exit 1; }
[ "${SKIP_INSTALL:-0}" = 1 ] || "$ADB" install -r "$APK" >/dev/null

# Welcome and add screens run without demo: real clusters on the device must never end up in store images.
# Debug build, hence readable via run-as; if there is a cluster store, we abort.
if "$ADB" shell run-as "$PKG" ls no_backup/kube-puls-store.bin >/dev/null 2>&1; then
  echo "ERROR: Clusters are set up on the device (kube-puls-store.bin). Clear the app data first" >&2
  echo "        (adb shell pm clear $PKG) or use a fresh emulator." >&2
  exit 1
fi

# Fixed screen size and orientation, light appearance, quiet status bar (SystemUI demo mode).
OLD_ACCEL="$("$ADB" shell settings get system accelerometer_rotation | tr -d '\r')"
OLD_ROT="$("$ADB" shell settings get system user_rotation | tr -d '\r')"
OLD_DEMO="$("$ADB" shell settings get global sysui_demo_allowed | tr -d '\r')"
OLD_NIGHT="$("$ADB" shell cmd uimode night | tr -d '\r' | sed -n 's/^Night mode: //p')"
# Restore previous overrides (empty if none was set) and the app language exactly.
OLD_SIZE="$("$ADB" shell wm size | tr -d '\r' | sed -n 's/^Override size: //p')"
OLD_DENSITY="$("$ADB" shell wm density | tr -d '\r' | sed -n 's/^Override density: //p')"
OLD_LOCALES="$("$ADB" shell cmd locale get-app-locales "$PKG" 2>/dev/null | tr -d '\r' | sed -n 's/.* are \[\(.*\)\]$/\1/p')"
OLD_ZONE="$("$ADB" shell getprop persist.sys.timezone | tr -d '\r')"
cleanup() {
  "$ADB" shell cmd alarm set-timezone "${OLD_ZONE:-GMT}" >/dev/null 2>&1 || true
  "$ADB" shell am broadcast -a com.android.systemui.demo -e command exit >/dev/null || true
  "$ADB" shell cmd locale set-app-locales "$PKG" --locales "${OLD_LOCALES:-}" >/dev/null 2>&1 || true
  if [ -n "$OLD_SIZE" ]; then "$ADB" shell wm size "$OLD_SIZE" >/dev/null || true; else "$ADB" shell wm size reset >/dev/null || true; fi
  if [ -n "$OLD_DENSITY" ]; then "$ADB" shell wm density "$OLD_DENSITY" >/dev/null || true; else "$ADB" shell wm density reset >/dev/null || true; fi
  "$ADB" shell settings put system accelerometer_rotation "${OLD_ACCEL:-1}" >/dev/null || true
  "$ADB" shell settings put system user_rotation "${OLD_ROT:-0}" >/dev/null || true
  [ "$OLD_DEMO" = null ] && "$ADB" shell settings delete global sysui_demo_allowed >/dev/null 2>&1 \
    || "$ADB" shell settings put global sysui_demo_allowed "${OLD_DEMO:-0}" >/dev/null 2>&1 || true
  "$ADB" shell cmd uimode night "${OLD_NIGHT:-auto}" >/dev/null 2>&1 || true
}
trap cleanup EXIT
"$ADB" shell wm size 1080x1920
"$ADB" shell wm density 420
"$ADB" shell settings put system accelerometer_rotation 0
"$ADB" shell settings put system user_rotation 0
"$ADB" shell cmd uimode night no >/dev/null
"$ADB" shell settings put global sysui_demo_allowed 1
demo() { "$ADB" shell am broadcast -a com.android.systemui.demo -e command "$@" >/dev/null; }
demo enter
# The history shows real times: a time zone in which it is now after nine in the morning. shot()
# puts the same time into the status bar. The sign of these zones is reversed: Etc/GMT-3 is UTC+3.
offset=$((9 - $(date -u +%-H)))
[ "$offset" -ge -12 ] || offset=$((offset + 24))
"$ADB" shell cmd alarm set-timezone "Etc/GMT$([ "$offset" -gt 0 ] && echo - || echo +)${offset#-}" >/dev/null
demo battery -e level 100 -e plugged false
demo network -e wifi show -e level 4 -e fully true -e mobile hide
demo notifications -e visible false

shot() { # <dir> <file> <demo:true|false> [kp.screen] [scroll up by pixels]
  local dir="$HERE/$1" file="$2" isdemo="$3" screen="${4:-}" scroll="${5:-0}"
  mkdir -p "$dir"
  "$ADB" shell am force-stop "$PKG"
  local args=(--ez kp.demo "$isdemo")
  [ -n "$screen" ] && args+=(--es kp.screen "$screen")
  # -W waits for the start; "Error" in the text means the activity is missing (am still exits with 0).
  local out; out="$("$ADB" shell am start -W -n "$PKG/.MainActivity" "${args[@]}")"
  case "$out" in *Error*) echo "ERROR: start failed for $file: $out" >&2; exit 1 ;; esac
  sleep "$WAIT"
  # In steps of at most 800 px and slowly, so that the list does not keep rolling.
  while [ "$scroll" -gt 0 ]; do
    local step=$((scroll > 800 ? 800 : scroll))
    "$ADB" shell input swipe 540 1600 540 $((1600 - step)) 1500
    scroll=$((scroll - step)); sleep 1
  done
  demo clock -e hhmm "$("$ADB" shell date +%H%M | tr -d '\r')"
  sleep 1
  # First into a temporary file, so that an error does not overwrite the committed screenshot.
  "$ADB" exec-out screencap -p > "$dir/.$file.tmp"
  [ -s "$dir/.$file.tmp" ] || { echo "ERROR: empty screenshot $file" >&2; rm -f "$dir/.$file.tmp"; exit 1; }
  mv "$dir/.$file.tmp" "$dir/$file"
  echo "$dir/$file"
}

for loc in de-DE en-US; do
  "$ADB" shell cmd locale set-app-locales "$PKG" --locales "$loc" >/dev/null
  shot "$loc" 01-willkommen.png       false
  shot "$loc" 02-uebersicht.png       true
  shot "$loc" 03-detail-staging.png   true detail:Staging
  # The demo names its first cluster in the app's language.
  production=Production; [ "$loc" = de-DE ] && production=Produktion
  shot "$loc" 04-detail-produktion.png true "detail:$production"
  shot "$loc" 05-verlauf.png          true history
  shot "$loc" 06-sicherheit.png       true "detail:$production" 2960
  # 07-widgets.png comes from apps/ios/AppStore/screenshots/widgets.sh
  shot "$loc" 08-hinzufuegen.png      false add
done
"$ADB" shell am force-stop "$PKG"
