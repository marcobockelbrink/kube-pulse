#!/usr/bin/env bash
# Page checker for the static site. Usage: check.sh [DIR]  (default: site/public)
# Exit 0 = ok, exit 1 = at least one finding, one line per finding: "FILE: reason".
set -uo pipefail
export LC_ALL=C # all patterns are ASCII; grep -i on the long joined lines is many times faster this way

root="${1:-$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/public}"
if [ ! -d "$root" ]; then
  echo "$root: directory not found" >&2
  exit 2
fi
root="$(cd "$root" && pwd)"
status=0
STATS_TAG='<script defer src="/statistik/script.js" data-website-id="c8191499-b332-4e68-b94e-b1ba174f9ab8" data-host-url="/statistik" data-do-not-track="true"></script>'

report() { # file reason
  echo "$1: $2"
  status=1
}

# Counterpart of a page directory: de <-> en, datenschutz <-> en/privacy, impressum <-> en/imprint, else same path under en/.
pair_of() {
  case "$1" in
    de) echo "en" ;;
    datenschutz) echo "en/privacy" ;;
    impressum) echo "en/imprint" ;;
    en/imprint) echo "impressum" ;;
    en/privacy) echo "datenschutz" ;;
    en) echo "de" ;;
    en/*) echo "${1#en/}" ;;
    *) echo "en/$1" ;;
  esac
}

# Resolve a link target (no scheme) to a file under $root; succeed if it exists.
resolves() { # page_dir target
  local t="${2%%#*}" base
  t="${t%%\?*}"
  [ -z "$t" ] && return 0
  case "$t" in
    /*) base="$root$t" ;;
    *) base="$1/$t" ;;
  esac
  [ -f "$base" ] || { [ -d "$base" ] && [ -f "$base/index.html" ]; }
}

check_page() { # abs_file
  local f="$1" rel dir pdir content ref val tag rv ok_rel tok
  rel="${f#"$root"/}"
  pdir="$(dirname "$f")"
  content="$(tr '\n\r\t' '   ' <"$f")"

  grep -qiE '<html[^>]*[[:space:]]lang=' <<<"$content" || report "$rel" "missing html lang"
  grep -qiE '<title[ >]' <<<"$content" || report "$rel" "missing title"
  grep -qiE 'hreflang=' <<<"$content" || report "$rel" "missing hreflang link"

  # Visitor statistics (Umami via /statistik/ on the own address): exactly this tag is required and
  # is the only script allowed. It is cut out before the checks below, which keep flagging any other
  # script; /statistik/script.js is proxied by Caddy, so it is not a file under public/.
  local n_stats rest="${content//"$STATS_TAG"/}"
  n_stats=$(( (${#content} - ${#rest}) / ${#STATS_TAG} ))
  if [ "$n_stats" -eq 1 ]; then
    content="$rest"
  elif [ "$n_stats" -eq 0 ]; then
    report "$rel" "missing statistics script"
  else
    report "$rel" "statistics script more than once"
  fi
  # Structured data for search engines is a data block, never executed (the CSP does not apply to it).
  # Only this exact form without any "<" inside is cut out; every other script stays a finding.
  content="$(sed -E 's#<script type="application/ld\+json">[^<]*</script>##g' <<<"$content")"
  # Store links must carry a Umami click event.
  while IFS= read -r tag; do
    [ -z "$tag" ] && continue
    grep -qiE '[[:space:]]data-umami-event=' <<<"$tag" || report "$rel" "store link without data-umami-event"
  done < <(grep -oiE '<a[[:space:]][^>]*href="https://(apps\.apple\.com|play\.google\.com)/[^>]*>' <<<"$content")

  grep -qiE '[[:space:]]style[[:space:]]*=' <<<"$content" && report "$rel" "inline style attribute"
  grep -qiE '<style([[:space:]>/]|$)' <<<"$content" && report "$rel" "inline style element"
  grep -qiE '<script([[:space:]>/]|$)' <<<"$content" && report "$rel" "script element"
  grep -qiE 'data:' <<<"$content" && report "$rel" "data: URI"

  # External resources: every src= and every <link href=> must be relative, except <link> with
  # rel canonical/alternate/author (plain references, nothing is loaded). Allow-list, so new rel
  # values (preconnect, dns-prefetch, prefetch, ...) are flagged by default.
  while IFS= read -r ref; do
    [ -z "$ref" ] && continue
    val="${ref#*=}"; val="${val//[\"\']/}"
    case "$val" in
      *://*|//*) report "$rel" "external resource: $val" ;;
    esac
  done < <(grep -oiE "[[:space:]](src|poster)[[:space:]]*=[[:space:]]*(\"[^\"]*\"|'[^']*')" <<<"$content")
  while IFS= read -r tag; do
    [ -z "$tag" ] && continue
    rv="$(grep -oiE "[[:space:]]rel[[:space:]]*=[[:space:]]*(\"[^\"]*\"|'[^']*'|[^[:space:]>]+)" <<<"$tag" | head -n1)"
    rv="${rv#*=}"; rv="${rv//[\"\']/}"; rv="$(tr '[:upper:]' '[:lower:]' <<<"$rv")"
    ok_rel=1
    for tok in $rv; do
      case "$tok" in canonical|alternate|author) ;; *) ok_rel=0 ;; esac
    done
    [ "$ok_rel" -eq 1 ] && [ -n "$rv" ] && continue
    ref="$(grep -oiE "[[:space:]]href[[:space:]]*=[[:space:]]*(\"[^\"]*\"|'[^']*')" <<<"$tag" | head -n1)"
    val="${ref#*=}"; val="${val//[\"\' ]/}"
    case "$val" in
      *://*|//*) report "$rel" "external resource: $val" ;;
    esac
  done < <(grep -oiE '<link[^>]*>' <<<"$content")

  # Every href/src without a scheme must resolve to a file.
  while IFS= read -r ref; do
    [ -z "$ref" ] && continue
    val="${ref#*=}"; val="${val//[\"\' ]/}"
    case "$val" in
      "" | \#* | *:* | //*) continue ;;
    esac
    resolves "$pdir" "$val" || report "$rel" "broken link: $val"
  done < <(grep -oiE "[[:space:]](href|src|poster)[[:space:]]*=[[:space:]]*(\"[^\"]*\"|'[^']*')" <<<"$content")

  # Language pair (index.html pages only).
  if [ "$(basename "$f")" = "index.html" ]; then
    dir="${rel%index.html}"; dir="${dir%/}"
    local pair; pair="$(pair_of "$dir")"
    local target="$root/${pair:+$pair/}index.html"
    [ -f "$target" ] || report "$rel" "missing language pair: ${pair:+$pair/}index.html"
  fi
}

found=0
while IFS= read -r -d '' f; do
  found=1
  check_page "$f"
done < <(find "$root" -type f -name '*.html' -print0 | sort -z)

[ "$found" -eq 1 ] || report "$root" "no HTML pages found"
exit "$status"
