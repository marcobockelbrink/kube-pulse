#!/usr/bin/env bash
# Widget-Bilder für App Store und Google Play. Die Widgets zeichnet der echte Code der Apps mit erfundenen Clustern
# (Tests `rendersStoreShots` und `WidgetDataTest`), Hintergrund und Uhr sind gestaltet. Ergebnis je Sprache:
#   {de-DE,en-US}/05-widgets.png, 06-lockscreen.png (1320×2868), ipad/{…}/05-widgets.png (2064×2752),
#   apps/android/play/screenshots/{…}/07-widgets.png (1080×1920).
#
# Aufruf aus dem Repo-Wurzelverzeichnis: bash apps/ios/AppStore/screenshots/widgets.sh
# Umgebung: SIM_UDID (iPhone-Simulator, Pflicht ohne SKIP_RENDER), SHOTS (Ordner der gezeichneten Widgets),
#           SKIP_RENDER=1 (vorhandene Widgets nehmen), DERIVED, CHROME.
set -euo pipefail

HERE="$(cd "$(dirname "$0")" && pwd)"
REPO="$(cd "$HERE/../../../.." && pwd)"
PLAY="$REPO/apps/android/play/screenshots"
CHROME="${CHROME:-/Applications/Google Chrome.app/Contents/MacOS/Google Chrome}"
DERIVED="${DERIVED:-$HOME/kube-pulse-dev/DerivedData-shots}"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
SHOTS="${SHOTS:-$TMP/shots}"
mkdir -p "$SHOTS/de" "$SHOTS/en" "$SHOTS/android"
SHOTS="$(cd "$SHOTS" && pwd)"

if [ "${SKIP_RENDER:-0}" != 1 ]; then
  rm -f "$SHOTS"/{de,en,android}/*.png  # nie alte Bilder weiterverwenden
  : "${SIM_UDID:?SIM_UDID fehlt (xcrun simctl list devices)}"
  for lang in de en; do
    region=DE; [ "$lang" = en ] && region=US
    TEST_RUNNER_KP_STORE_SHOTS="$SHOTS/$lang" xcodebuild test -quiet -project "$REPO/apps/ios/KubePulse.xcodeproj" \
      -scheme KubePulse -destination "id=$SIM_UDID" -derivedDataPath "$DERIVED" -only-testing:KubePulseTests/WidgetTests \
      -testLanguage "$lang" -testRegion "$region"
  done
  (cd "$REPO/apps/android" && KP_STORE_SHOTS="$SHOTS/android" ./gradlew -q :app:testDebugUnitTest --tests '*WidgetDataTest*' --rerun)
fi

# Chrome meldet fehlende Bilder nicht: vorher prüfen, sonst entstünden leere Store-Bilder.
for lang in de en; do
  for f in "$lang"/{large,medium,small-red,small-green,rect,circle}.png "android/$lang"-{large,small,compact}.png; do
    [ -s "$SHOTS/$f" ] || { echo "FEHLER: $SHOTS/$f fehlt" >&2; exit 1; }
  done
done

img() { echo "<img src=\"file://$SHOTS/$1\" alt=\"\" style=\"--iw:$2;--ih:$3\" ${4:-}>"; }

page() { # <ziel> <breite> <höhe> <kopfhöhe> <schriftfaktor> <panelbreite> <panelhöhe> <px je pt> <klasse> <sprache> <überschrift> <inhalt>
  local html="$TMP/page.html" out="$TMP/out.png"
  rm -f "$out"
  cat > "$html" <<HTML
<!doctype html><html lang="${10}"><head><meta charset="utf-8"><link rel="stylesheet" href="file://$HERE/frame/widgets.css">
<style>:root{--w:$2px;--h:$3px;--head:$4px;--s:$5px;--pw:$6px;--ph:$7px;--u:$8px}</style></head>
<body class="$9"><main class="page"><header class="head"><p class="brand">Kube Pulse</p><h1>${11}</h1></header>
<div class="panel">${12}</div></main></body></html>
HTML
  "$CHROME" --headless=new --disable-gpu --hide-scrollbars --force-device-scale-factor=1 --user-data-dir="$TMP/chrome" \
    --window-size="$2,$3" --screenshot="$out" "file://$html" 2>/dev/null
  [ -s "$out" ] || { echo "FEHLER: Chrome hat $1 nicht gezeichnet" >&2; exit 1; }
  local got; got="$(sips -g pixelWidth -g pixelHeight "$out" | awk '/pixel/ {print $2}' | paste -sd x -)"
  [ "$got" = "$2x$3" ] || { echo "FEHLER: $1 ist $got, erwartet $2x$3" >&2; exit 1; }
  # Ohne Alphakanal (App Store) und kleiner, falls Pillow da ist.
  (cd "$TMP" && python3 - "$out" <<'PY'
import sys
try: from PIL import Image
except ImportError: sys.exit(0)
Image.open(sys.argv[1]).convert("RGB").save(sys.argv[1], optimize=True)
PY
  )
  mv "$out" "$1"
  echo "$1 ($got)"
}

for lang in de en; do
  if [ "$lang" = de ]; then
    store=de-DE home="Die Ampel deiner Cluster als Widget" lock="Widget für den Sperrbildschirm: Status ohne Clusternamen" date="Mittwoch, 23. Dezember"
  else
    store=en-US home="Your clusters’ traffic light as a widget" lock="Lock screen widget: status without cluster names" date="Wednesday, December 23"
  fi
  time='<div class="time">9:41</div>'
  phone="$time<div class=\"grid\">$(img $lang/large.png 364 382)$(img $lang/small-red.png 170 170)$(img $lang/small-green.png 170 170)$(img $lang/medium.png 364 170)</div>"
  page "$HERE/$store/05-widgets.png" 1320 2868 599 1 980 2129 2.2273 ios "$lang" "$home" "$phone"
  locked="<div class=\"date\">$date</div><div class=\"clock\">9:41</div><div class=\"lock\">$(img $lang/rect.png 172 76)$(img $lang/circle.png 76 76 'class="round"')</div>"
  page "$HERE/$store/06-lockscreen.png" 1320 2868 599 1 980 2129 3.1 ios "$lang" "$lock" "$locked"
  mkdir -p "$HERE/ipad/$store"
  pad="$time<div class=\"grid\">$(img $lang/large.png 364 382)<div class=\"grid side\">$(img $lang/small-red.png 170 170)$(img $lang/small-green.png 170 170)$(img $lang/medium.png 364 170)</div></div>"
  page "$HERE/ipad/$store/05-widgets.png" 2064 2752 860 1.75 1900 1420 2.28 "ios pad" "$lang" "$home" "$pad"
  droid="$time<div class=\"grid\">$(img android/$lang-large.png 364 258)$(img android/$lang-small.png 364 142)$(img android/$lang-compact.png 364 62)</div>"
  page "$PLAY/$store/07-widgets.png" 1080 1920 430 0.82 860 1380 1.95 android "$lang" "$home" "$droid"
done
