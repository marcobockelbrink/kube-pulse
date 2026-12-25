#!/usr/bin/env bash
# Prüft, dass Logger/os_log/Signposts in App und KubePulseKit nur unter
# `#if DEBUG` stehen: Release-Builds protokollieren nichts (keine Tokens,
# URLs, Namen oder Zertifikate im Systemprotokoll, auch nicht versehentlich).
# Erlaubt sind die Treffer nur in einem aktiven `#if DEBUG`-Zweig (verschachtelt
# möglich, `#else` beendet den Debug-Zweig). Generierter Code ist ausgenommen.
# Aufruf: apps/ios/scripts/check-debug-only-logging.sh  (oder make -C apps/ios check-debug-only-logging)
set -euo pipefail

IOS_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
PATTERN='(^|[^A-Za-z_])(import[[:space:]]+(os|OSLog|os[.]log)([[:space:]]|$)|Logger[[:space:]]*[(]|os_log[[:space:]]*[(]|os_signpost|OSSignposter|OSLog[[:space:]]*[(]|NSLog[[:space:]]*[(]|debugPrint[[:space:]]*[(]|dump[[:space:]]*[(]|print[[:space:]]*[(])'

fail=0
while IFS= read -r -d '' f; do
  out="$(awk -v pat="${PATTERN}" '
    # Stapel: 1 = aktiver DEBUG-Zweig, 0 = sonst
    /^[[:space:]]*#if[[:space:]]/ { n++; st[n] = ($0 ~ /^[[:space:]]*#if[[:space:]]+DEBUG[[:space:]]*($|\/\/)/) ? 1 : 0; next }
    /^[[:space:]]*#(else|elseif)/ { if (n > 0) st[n] = 0; next }
    /^[[:space:]]*#endif/ { if (n > 0) n--; next }
    /^[[:space:]]*\/\// { next }
    $0 ~ pat {
      ok = 0
      for (i = 1; i <= n; i++) if (st[i] == 1) ok = 1
      if (!ok) printf "%s:%d: %s\n", FILENAME, NR, $0
    }
  ' "${f}")"
  if [ -n "${out}" ]; then
    echo "${out}" >&2
    fail=1
  fi
done < <(find "${IOS_DIR}/KubePulse" "${IOS_DIR}/Widgets" "${IOS_DIR}/Watch" "${IOS_DIR}/WatchWidgets" "${IOS_DIR}/NotificationService" "${IOS_DIR}/KubePulseKit/Sources" -name '*.swift' -not -path '*/Generated/*' -print0)

if [ "${fail}" = 1 ]; then
  echo "::error::Protokollierung außerhalb von #if DEBUG gefunden (siehe oben)" >&2
  exit 1
fi
echo "ok: Logger/os_log/Signposts nur unter #if DEBUG"
