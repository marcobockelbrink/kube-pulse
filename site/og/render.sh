#!/usr/bin/env bash
# Renders og/card.html to public/assets/og/kube-pulse-{de,en}.png with headless Chrome.
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
chrome="${CHROME:-/Applications/Google Chrome.app/Contents/MacOS/Google Chrome}"
profile="$(mktemp -d "${TMPDIR:-/tmp}/kp-og.XXXXXX")"
trap 'rm -rf "$profile"' EXIT
for lang in de en; do
  "$chrome" --headless=new --user-data-dir="$profile" --no-first-run --hide-scrollbars --force-device-scale-factor=1 \
    --allow-file-access-from-files --window-size=1200,630 --virtual-time-budget=3000 \
    --screenshot="$here/../public/assets/og/kube-pulse-$lang.png" "file://$here/card.html#$lang"
done
