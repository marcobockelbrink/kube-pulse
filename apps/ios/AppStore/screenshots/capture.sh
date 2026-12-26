#!/usr/bin/env bash
# Raw screenshots of the demo view (debug build only) for the App Store and the website.
# Builds the app, starts the simulator "iPhone 17 Pro Max" and takes four scenes per
# language into raw/<language>/. After that: render.sh.
#
# iPad (no frame, dark, directly for App Store Connect):
#   DEVICE="iPad Pro 13-inch (M5)" APPEARANCE=dark OUT=apps/ios/AppStore/screenshots/ipad \
#     STORE_DIRS=1 bash apps/ios/AppStore/screenshots/capture.sh
#
# Run from the repo root: bash apps/ios/AppStore/screenshots/capture.sh
# Environment: DEVICE (default: "iPhone 17 Pro Max"), SIM_UDID (default: device DEVICE of the latest iOS runtime),
#           APPEARANCE (light|dark, default light), OUT (target directory, default raw/),
#           STORE_DIRS=1 (subdirectories de-DE/en-US instead of de/en),
#           DERIVED (default: ~/kube-pulse-dev/DerivedData-shots, outside the repo),
#           SKIP_BUILD=1 (use the existing build), WAIT (seconds per scene, default 4).
set -euo pipefail

HERE="$(cd "$(dirname "$0")" && pwd)"
IOS="$(cd "$HERE/../.." && pwd)"
RAW="${OUT:-$HERE/raw}"
mkdir -p "$RAW"
RAW="$(cd "$RAW" && pwd)"  # absolute: island() reads the image from /
DEVICE="${DEVICE:-iPhone 17 Pro Max}"
APPEARANCE="${APPEARANCE:-light}"
BUNDLE=io.github.marcobockelbrink.kubepulse
DERIVED="${DERIVED:-$HOME/kube-pulse-dev/DerivedData-shots}"
WAIT="${WAIT:-4}"
SIM_UDID="${SIM_UDID:-$(xcrun simctl list -j devices available | (cd / && python3 -I -c '
import json, sys
import re
def ver(rt):  # latest iOS runtime first
    return [int(x) for x in re.findall(r"\d+", rt.split("iOS-")[-1])]
for rt, devs in sorted(json.load(sys.stdin)["devices"].items(), key=lambda kv: ver(kv[0]), reverse=True):
    for d in devs:
        if d["name"] == sys.argv[1]:
            print(d["udid"]); sys.exit(0)' "$DEVICE"))}"
[ -n "$SIM_UDID" ] || { echo "ERROR: no simulator '$DEVICE' found" >&2; exit 1; }

if [ "${SKIP_BUILD:-0}" != 1 ]; then
  xcodebuild -project "$IOS/KubePulse.xcodeproj" -scheme KubePulse -configuration Debug \
    -destination "id=$SIM_UDID" -derivedDataPath "$DERIVED" build -quiet
fi
APP="$DERIVED/Build/Products/Debug-iphonesimulator/KubePulse.app"
[ -d "$APP" ] || { echo "ERROR: $APP is missing" >&2; exit 1; }

# Other simulators may be running: always name the UDID, never "booted".
xcrun simctl boot "$SIM_UDID" 2>/dev/null || true
xcrun simctl bootstatus "$SIM_UDID" -b >/dev/null
xcrun simctl ui "$SIM_UDID" appearance "$APPEARANCE"
status_bar() {
  xcrun simctl status_bar "$SIM_UDID" override --time 9:41 --batteryState charged --batteryLevel 100 \
    --dataNetwork wifi --wifiMode active --wifiBars 3 --cellularMode active --cellularBars 4
}
status_bar
xcrun simctl install "$SIM_UDID" "$APP"

subdir() { # <language> → subdirectory
  if [ "${STORE_DIRS:-0}" = 1 ]; then [ "$1" = en ] && echo en-US || echo de-DE; else echo "$1"; fi
}

# Puts the simulator's own language back, also after an abort (takes effect at its next boot).
restore_language() {
  local langs locale
  langs="$(plutil -extract AppleLanguages xml1 -o - "$OLD_PREFS" 2>/dev/null)" || langs=""  # the whole list, in order
  locale="$(plutil -extract AppleLocale raw -o - "$OLD_PREFS" 2>/dev/null)" || locale=""
  rm -f "$OLD_PREFS"
  if [ -n "$langs" ]; then xcrun simctl spawn "$SIM_UDID" defaults write -g AppleLanguages "$langs" || true
  else xcrun simctl spawn "$SIM_UDID" defaults delete -g AppleLanguages || true; fi
  if [ -n "$locale" ]; then xcrun simctl spawn "$SIM_UDID" defaults write -g AppleLocale "$locale" || true
  else xcrun simctl spawn "$SIM_UDID" defaults delete -g AppleLocale || true; fi
}

# The iPad status bar shows the date in the language of the system, not of the app: switch the simulator itself.
system_language() { # <language>
  case "$DEVICE" in iPad*) ;; *) return 0 ;; esac
  local locale=de_DE; [ "$1" = en ] && locale=en_US
  if [ -z "${OLD_PREFS:-}" ]; then
    OLD_PREFS="$(mktemp)"
    xcrun simctl spawn "$SIM_UDID" defaults export -g - > "$OLD_PREFS"
    trap restore_language EXIT
  fi
  xcrun simctl spawn "$SIM_UDID" defaults write -g AppleLanguages -array "${locale/_/-}"
  xcrun simctl spawn "$SIM_UDID" defaults write -g AppleLocale "$locale"
  xcrun simctl shutdown "$SIM_UDID"
  xcrun simctl boot "$SIM_UDID"
  xcrun simctl bootstatus "$SIM_UDID" -b >/dev/null
  status_bar
}

shot() { # <language> <file> <arguments…>
  local lang="$1" file="$2"; shift 2
  local locale=de_DE; [ "$lang" = en ] && locale=en_US
  local out="$RAW/$(subdir "$lang")/$file"
  # Always portrait, even if the simulator was last in landscape (store images are portrait).
  xcrun simctl launch --terminate-running-process "$SIM_UDID" "$BUNDLE" \
    -AppleLanguages "($lang)" -AppleLocale "$locale" -KPDemoOrientation portrait "$@" >/dev/null
  sleep "$WAIT"
  local try
  for try in 1 2 3; do
    xcrun simctl io "$SIM_UDID" screenshot --type=png "$out" >/dev/null
    island "$out" || break
    echo "Dynamic Island visible, trying again ($try): $file" >&2
    sleep 2
  done
  island "$out" && { echo "ERROR: Dynamic Island in $file" >&2; exit 1; }
  echo "$out"
}

# Success (0) if there is black at the top center: the Dynamic Island sometimes shows up
# briefly. Only checks if Pillow is there; Python runs in /, not in the repo.
island() { # <bild>
  # Light iPhone only: the iPad has no island, and in dark mode the top center would always be almost black.
  case "$DEVICE" in iPhone*) ;; *) return 1 ;; esac
  [ "$APPEARANCE" = light ] || return 1
  (cd / && python3 -c 'import PIL' 2>/dev/null) || return 1
  (cd / && python3 - "$1") <<'PY'
import sys
from PIL import Image
im = Image.open(sys.argv[1]).convert("RGB")
r, g, b = im.getpixel((im.width // 2, 75))
sys.exit(0 if r + g + b < 60 else 1)
PY
}

for lang in de en; do
  mkdir -p "$RAW/$(subdir "$lang")"
  system_language "$lang"
  shot "$lang" 01-overview.png  -KPDemo mixed
  shot "$lang" 02-detail.png    -KPDemo mixed -KPDemoOpen Staging
  shot "$lang" 03-history.png   -KPDemo mixed -KPDemoHistory
  shot "$lang" 04-all-green.png -KPDemo green
done
xcrun simctl terminate "$SIM_UDID" "$BUNDLE" 2>/dev/null || true
