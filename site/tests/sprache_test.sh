#!/usr/bin/env bash
# Behaviour test for the addresses in site/caddy/kube-puls.caddy, against the real Caddy
# version of the server (caddy:2.11.9) and the real pages:
#  - "/" has no page of its own: German as the browser's first language goes to /de/, everyone else
#    to /en/, including clients that send no language at all (search engines, link previews);
#  - the former German address /?lang=de moves permanently to /de/ and keeps campaign parameters;
#  - .../index.html moves permanently to the directory, never to another host;
#  - /de/ and /en/ answer everyone the same way, no cookie is set.
# What the pages say about themselves (canonical, hreflang, sitemap) is checked by seo_test.sh.
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
block="$here/../caddy/kube-puls.caddy"
public="$(cd "$here/../public" && pwd)"
image="caddy:2.11.9"
id="kp-lang-$$"
port="${KP_LANG_PORT:-18090}"

tmp="$(mktemp -d "${TMPDIR:-/tmp}/kp-sprache.XXXXXX")"
trap 'docker rm -f "$id" >/dev/null 2>&1 || true; rm -rf "$tmp"' EXIT

# The real block, only made local: plain HTTP on :8080 and a local root.
{
  printf '{\n\tauto_https off\n}\n(sicherheitskopfzeilen) {\n}\n&(geosperre) {\n}\n'
  sed -e 's#^kube-pulse.app {#:8080 {#' -e 's#/etc/caddy/kube-puls#/srv/site#' "$block" | awk '/^# Old address/{exit} {print}'
} >"$tmp/Caddyfile"
docker run -d --name "$id" -p "127.0.0.1:$port:8080" -v "$tmp/Caddyfile:/etc/caddy/Caddyfile:ro" \
  -v "$public:/srv/site:ro" "$image" >/dev/null
base="http://127.0.0.1:$port"
ready=0
for _ in $(seq 1 100); do curl -fs -o /dev/null "$base/en/" && { ready=1; break; }; sleep 0.2; done
[ "$ready" -eq 1 ] || { echo "FAIL caddy not ready after 20s"; docker logs "$id" 2>&1 | tail -5; exit 1; }

fail=0
# expect name path accept-language("-" = none) wanted ("200" or "302 /target")
expect() {
  local args=(-s -o /dev/null -D "$tmp/head") got
  [ "$3" = - ] || args+=(-H "Accept-Language: $3")
  curl "${args[@]}" "$base$2"
  got="$(tr -d '\r' <"$tmp/head" | awk 'NR==1{c=$2} tolower($1)=="location:"{l=" "$2} END{print c l}')"
  if grep -qi '^set-cookie:' "$tmp/head"; then echo "FAIL $1: sets a cookie"; fail=1; fi
  if [ "$got" = "$4" ]; then echo "ok   $1"; else echo "FAIL $1: got '$got', want '$4'"; fail=1; fi
}
expect "English browser goes to /en/" / "en-US,en;q=0.9" "302 /en/"
expect "French browser goes to /en/" / "fr-FR,fr;q=0.9,en;q=0.8" "302 /en/"
expect "English first, German second goes to /en/" / "en-GB,en;q=0.9,de;q=0.8" "302 /en/"
expect "a language starting with de- letters is not German" / "den" "302 /en/"
expect "campaign parameters survive" "/?utm_source=x" "en" "302 /en/?utm_source=x"
expect "German browser goes to /de/" / "de-DE,de;q=0.9,en;q=0.8" "302 /de/"
expect "Austrian browser goes to /de/" / "de-AT" "302 /de/"
expect "upper case is German too" / "DE" "302 /de/"
expect "campaign parameters survive in German" "/?utm_source=x" "de" "302 /de/?utm_source=x"
expect "no language (search engine) goes to /en/" / - "302 /en/"
expect "no real preference (*) goes to /en/" / "*" "302 /en/"
expect "old German address moves for good" "/?lang=de" - "301 /de/"
expect "old German address, English browser" "/?lang=de" "en-US,en;q=0.9" "301 /de/"
expect "old German address keeps campaign parameters" "/?lang=de&utm_source=x" "en" "301 /de/?utm_source=x"
expect "German page answers search engines" /de/ - "200"
expect "German page stays for English browsers" /de/ "en-US,en;q=0.9" "200"
expect "English page stays for German browsers" /en/ "de-DE" "200"
expect "privacy page is not redirected" /datenschutz/ "en-US" "200"
expect "legal notice is not redirected" /impressum/ "en-US" "200"
expect "/index.html moves to /" /index.html - "301 /"
expect "/de/index.html moves to /de/" /de/index.html - "301 /de/"
expect "/en/privacy/index.html moves to its directory" /en/privacy/index.html - "301 /en/privacy/"
expect "index.html never leads to another host" "//evil.example/index.html" - "404"

for lang in de en; do
  curl -s -o /dev/null -D "$tmp/head" -H "Accept-Language: $lang" "$base/"
  if grep -qiE '^vary:.*accept-language' "$tmp/head"; then echo "ok   caches keep the languages apart ($lang)"
  else echo "FAIL no 'Vary: Accept-Language' on / ($lang)"; fail=1; fi
done

exit "$fail"
