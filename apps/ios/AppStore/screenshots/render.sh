#!/usr/bin/env bash
# Frames the raw images from raw/ (capture.sh) for the App Store: blue background,
# headline from the store texts, image centered. Result: {de-DE,en-US}/0N-*.png,
# exactly 1320×2868. Then the site images (600×1304 as in site/public/index.html) into site/public/assets/screens/.
#
# Run from the repo root: bash apps/ios/AppStore/screenshots/render.sh
# Environment: CHROME (path to Chrome), SITE=0 (do not replace the site images).
set -euo pipefail

HERE="$(cd "$(dirname "$0")" && pwd)"
REPO="$(cd "$HERE/../../../.." && pwd)"
RAW="$HERE/raw"
SCREENS="$REPO/site/public/assets/screens"
CHROME="${CHROME:-/Applications/Google Chrome.app/Contents/MacOS/Google Chrome}"
W=1320 H=2868
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

# Headlines: short, from apps/ios/AppStore/{de-DE,en-US}/description.txt or promotional_text.txt.
headline() { # <language> <scene>
  case "$1:$2" in
    de:01-overview)  echo "Grün, Gelb oder Rot – auf einen Blick" ;;
    de:02-detail)    echo "Problem-Pods mit Grund, Exit-Code und Neustarts" ;;
    de:03-history)   echo "Was ist passiert, während du nicht hingeschaut hast?" ;;
    de:04-all-green) echo "Alle Nodes bereit, keine crashenden Pods" ;;
    en:01-overview)  echo "Green, yellow or red – at a glance" ;;
    en:02-detail)    echo "Problem pods with reason, exit code and restarts" ;;
    en:03-history)   echo "What happened while you weren’t looking?" ;;
    en:04-all-green) echo "All nodes ready, no crashing pods" ;;
    *) echo "ERROR: no headline for $1:$2" >&2; return 1 ;;
  esac
}

# Make store images smaller without loss (full color, no palette): oxipng/optipng,
# otherwise Pillow (optimize=True, RGB). Only taken over if smaller.
lossless() { # <file>
  if command -v oxipng >/dev/null; then oxipng -q -o 4 --strip safe "$1"
  elif command -v optipng >/dev/null; then optipng -quiet -o2 "$1"
  elif (cd "$TMP" && python3 -c 'import PIL') 2>/dev/null; then
    (cd "$TMP" && python3 - "$1") <<'PY'
import os, sys
from PIL import Image
p = sys.argv[1]
tmp = p + ".o.png"
Image.open(p).convert("RGB").save(tmp, optimize=True)
os.replace(tmp, p) if os.path.getsize(tmp) < os.path.getsize(p) else os.remove(tmp)
PY
  fi
}

# Make site images smaller: pngquant, otherwise Pillow (256 colors, dithered).
# Python runs in the empty $TMP, so that no modules are loaded from the working directory.
shrink() { # <file>
  if command -v pngquant >/dev/null; then
    pngquant --force --skip-if-larger --quality 80-95 --output "$1" -- "$1" || true
  elif (cd "$TMP" && python3 -c 'import PIL') 2>/dev/null; then
    (cd "$TMP" && python3 - "$1") <<'PY'
import os, sys
from PIL import Image
p = sys.argv[1]
q = Image.open(p).convert("RGB").quantize(colors=256, method=Image.Quantize.MEDIANCUT,
                                           dither=Image.Dither.FLOYDSTEINBERG)
tmp = p + ".q.png"
q.save(tmp, optimize=True)
os.replace(tmp, p) if os.path.getsize(tmp) < os.path.getsize(p) else os.remove(tmp)
PY
  fi
}

for lang in de en; do
  store=de-DE; [ "$lang" = en ] && store=en-US
  mkdir -p "$HERE/$store"
  for scene in 01-overview 02-detail 03-history 04-all-green; do
    src="$RAW/$lang/$scene.png"
    [ -f "$src" ] || { echo "ERROR: $src is missing (run capture.sh first)" >&2; exit 1; }
    text="$(headline "$lang" "$scene")"
    page="$TMP/$lang-$scene.html"
    # Values are fixed texts without & / | – so the sed replacement is safe.
    sed -e "s|{{LANG}}|$lang|" -e "s|{{CSS}}|file://$HERE/frame/frame.css|" \
        -e "s|{{HEADLINE}}|$text|" -e "s|{{ALT}}|$text|" -e "s|{{SHOT}}|file://$src|" \
        "$HERE/frame/frame.html" > "$page"
    out="$HERE/$store/$scene.png"
    "$CHROME" --headless=new --disable-gpu --hide-scrollbars --force-device-scale-factor=1 \
      --user-data-dir="$TMP/chrome" --window-size=$W,$H --screenshot="$out" "file://$page" 2>/dev/null
    got="$(sips -g pixelWidth -g pixelHeight "$out" | awk '/pixel/ {print $2}' | paste -sd x -)"
    [ "$got" = "${W}x${H}" ] || { echo "ERROR: $out is $got, expected ${W}x${H}" >&2; exit 1; }
    lossless "$out"
    echo "$out ($got)"
  done
done

if [ "${SITE:-1}" = 1 ]; then
  for lang in de en; do
    for pair in 01-overview:overview 02-detail:detail 03-history:log; do
      dst="$SCREENS/${pair#*:}-$lang.png"
      sips -z 1304 600 "$RAW/$lang/${pair%%:*}.png" --out "$dst" >/dev/null
      shrink "$dst"
      echo "$dst ($(sips -g pixelWidth -g pixelHeight "$dst" | awk '/pixel/ {print $2}' | paste -sd x -))"
    done
  done
fi
