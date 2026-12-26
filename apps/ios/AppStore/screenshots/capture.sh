#!/usr/bin/env bash
# Rohe Bildschirmfotos der Demo-Ansicht (nur Debug-Build) für App Store und Webseite.
# Baut die App, startet den Simulator „iPhone 17 Pro Max“ und fotografiert je Sprache
# vier Szenen nach raw/<sprache>/. Danach: render.sh.
#
# iPad (ohne Rahmen, dunkel, direkt für App Store Connect):
#   DEVICE="iPad Pro 13-inch (M5)" APPEARANCE=dark OUT=apps/ios/AppStore/screenshots/ipad \
#     STORE_DIRS=1 bash apps/ios/AppStore/screenshots/capture.sh
#
# Aufruf aus dem Repo-Wurzelverzeichnis: bash apps/ios/AppStore/screenshots/capture.sh
# Umgebung: DEVICE (Standard: „iPhone 17 Pro Max“), SIM_UDID (Standard: Gerät DEVICE der neuesten iOS-Laufzeit),
#           APPEARANCE (light|dark, Standard light), OUT (Zielordner, Standard raw/),
#           STORE_DIRS=1 (Unterordner de-DE/en-US statt de/en),
#           DERIVED (Standard: ~/kube-pulse-dev/DerivedData-shots, außerhalb des Repos),
#           SKIP_BUILD=1 (vorhandenen Build nehmen), WAIT (Sekunden je Szene, Standard 4).
set -euo pipefail

HERE="$(cd "$(dirname "$0")" && pwd)"
IOS="$(cd "$HERE/../.." && pwd)"
RAW="${OUT:-$HERE/raw}"
mkdir -p "$RAW"
RAW="$(cd "$RAW" && pwd)"  # absolut: island() liest das Bild aus /
DEVICE="${DEVICE:-iPhone 17 Pro Max}"
APPEARANCE="${APPEARANCE:-light}"
BUNDLE=io.github.marcobockelbrink.kubepulse
DERIVED="${DERIVED:-$HOME/kube-pulse-dev/DerivedData-shots}"
WAIT="${WAIT:-4}"
SIM_UDID="${SIM_UDID:-$(xcrun simctl list -j devices available | (cd / && python3 -I -c '
import json, sys
import re
def ver(rt):  # neueste iOS-Laufzeit zuerst
    return [int(x) for x in re.findall(r"\d+", rt.split("iOS-")[-1])]
for rt, devs in sorted(json.load(sys.stdin)["devices"].items(), key=lambda kv: ver(kv[0]), reverse=True):
    for d in devs:
        if d["name"] == sys.argv[1]:
            print(d["udid"]); sys.exit(0)' "$DEVICE"))}"
[ -n "$SIM_UDID" ] || { echo "FEHLER: kein Simulator „$DEVICE“ gefunden" >&2; exit 1; }

if [ "${SKIP_BUILD:-0}" != 1 ]; then
  xcodebuild -project "$IOS/KubePulse.xcodeproj" -scheme KubePulse -configuration Debug \
    -destination "id=$SIM_UDID" -derivedDataPath "$DERIVED" build -quiet
fi
APP="$DERIVED/Build/Products/Debug-iphonesimulator/KubePulse.app"
[ -d "$APP" ] || { echo "FEHLER: $APP fehlt" >&2; exit 1; }

# Andere Simulatoren können laufen: immer die UDID nennen, nie „booted“.
xcrun simctl boot "$SIM_UDID" 2>/dev/null || true
xcrun simctl bootstatus "$SIM_UDID" -b >/dev/null
xcrun simctl ui "$SIM_UDID" appearance "$APPEARANCE"
status_bar() {
  xcrun simctl status_bar "$SIM_UDID" override --time 9:41 --batteryState charged --batteryLevel 100 \
    --dataNetwork wifi --wifiMode active --wifiBars 3 --cellularMode active --cellularBars 4
}
status_bar
xcrun simctl install "$SIM_UDID" "$APP"

subdir() { # <sprache> → Unterordner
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

shot() { # <sprache> <datei> <argumente…>
  local lang="$1" file="$2"; shift 2
  local locale=de_DE; [ "$lang" = en ] && locale=en_US
  local out="$RAW/$(subdir "$lang")/$file"
  # Immer hochkant, auch wenn der Simulator zuletzt quer lag (Store-Bilder sind Hochformat).
  xcrun simctl launch --terminate-running-process "$SIM_UDID" "$BUNDLE" \
    -AppleLanguages "($lang)" -AppleLocale "$locale" -KPDemoOrientation portrait "$@" >/dev/null
  sleep "$WAIT"
  local try
  for try in 1 2 3; do
    xcrun simctl io "$SIM_UDID" screenshot --type=png "$out" >/dev/null
    island "$out" || break
    echo "Dynamic Island sichtbar, neuer Versuch ($try): $file" >&2
    sleep 2
  done
  island "$out" && { echo "FEHLER: Dynamic Island in $file" >&2; exit 1; }
  echo "$out"
}

# Erfolg (0), wenn oben mittig Schwarz liegt: Die Dynamic Island blendet sich manchmal
# kurz ein. Prüft nur, wenn Pillow da ist; Python läuft in /, nicht im Repo.
island() { # <bild>
  # Nur iPhone hell: Das iPad hat keine Island, dunkel wäre oben mittig immer fast schwarz.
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
