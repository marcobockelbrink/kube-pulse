#!/usr/bin/env bash
# Rohe Bildschirmfotos der Demo-Ansicht (nur Debug-Build) für App Store und Webseite.
# Baut die App, startet den Simulator „iPhone 17 Pro Max“ und fotografiert je Sprache
# vier Szenen nach raw/<sprache>/. Danach: render.sh.
#
# Aufruf aus dem Repo-Wurzelverzeichnis: bash apps/ios/AppStore/screenshots/capture.sh
# Umgebung: SIM_UDID (Standard: erstes Gerät „iPhone 17 Pro Max“),
#           DERIVED (Standard: ~/kube-pulse-dev/DerivedData-shots, außerhalb des Repos),
#           SKIP_BUILD=1 (vorhandenen Build nehmen), WAIT (Sekunden je Szene, Standard 4).
set -euo pipefail

HERE="$(cd "$(dirname "$0")" && pwd)"
IOS="$(cd "$HERE/../.." && pwd)"
RAW="$HERE/raw"
BUNDLE=io.github.marcobockelbrink.kubepulse
DERIVED="${DERIVED:-$HOME/kube-pulse-dev/DerivedData-shots}"
WAIT="${WAIT:-4}"
SIM_UDID="${SIM_UDID:-$(xcrun simctl list devices available | sed -n 's/^ *iPhone 17 Pro Max (\([0-9A-F-]*\)).*/\1/p' | head -1)}"
[ -n "$SIM_UDID" ] || { echo "FEHLER: kein Simulator iPhone 17 Pro Max gefunden" >&2; exit 1; }

if [ "${SKIP_BUILD:-0}" != 1 ]; then
  xcodebuild -project "$IOS/KubePulse.xcodeproj" -scheme KubePulse -configuration Debug \
    -destination "id=$SIM_UDID" -derivedDataPath "$DERIVED" build -quiet
fi
APP="$DERIVED/Build/Products/Debug-iphonesimulator/KubePulse.app"
[ -d "$APP" ] || { echo "FEHLER: $APP fehlt" >&2; exit 1; }

# Andere Simulatoren können laufen: immer die UDID nennen, nie „booted“.
xcrun simctl boot "$SIM_UDID" 2>/dev/null || true
xcrun simctl bootstatus "$SIM_UDID" -b >/dev/null
xcrun simctl ui "$SIM_UDID" appearance light
xcrun simctl status_bar "$SIM_UDID" override --time 9:41 --batteryState charged --batteryLevel 100 \
  --dataNetwork wifi --wifiMode active --wifiBars 3 --cellularMode active --cellularBars 4
xcrun simctl install "$SIM_UDID" "$APP"

shot() { # <sprache> <datei> <argumente…>
  local lang="$1" file="$2"; shift 2
  local locale=de_DE; [ "$lang" = en ] && locale=en_US
  xcrun simctl launch --terminate-running-process "$SIM_UDID" "$BUNDLE" \
    -AppleLanguages "($lang)" -AppleLocale "$locale" "$@" >/dev/null
  sleep "$WAIT"
  local try
  for try in 1 2 3; do
    xcrun simctl io "$SIM_UDID" screenshot --type=png "$RAW/$lang/$file" >/dev/null
    island "$RAW/$lang/$file" || break
    echo "Dynamic Island sichtbar, neuer Versuch ($try): $file" >&2
    sleep 2
  done
  island "$RAW/$lang/$file" && { echo "FEHLER: Dynamic Island in $file" >&2; exit 1; }
  echo "$RAW/$lang/$file"
}

# Erfolg (0), wenn oben mittig Schwarz liegt: Die Dynamic Island blendet sich manchmal
# kurz ein. Prüft nur, wenn Pillow da ist; Python läuft in /, nicht im Repo.
island() { # <bild>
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
  mkdir -p "$RAW/$lang"
  shot "$lang" 01-overview.png  -KPDemo mixed
  shot "$lang" 02-detail.png    -KPDemo mixed -KPDemoOpen Staging
  shot "$lang" 03-history.png   -KPDemo mixed -KPDemoHistory
  shot "$lang" 04-all-green.png -KPDemo green
done
xcrun simctl terminate "$SIM_UDID" "$BUNDLE" 2>/dev/null || true
